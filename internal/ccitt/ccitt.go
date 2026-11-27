// Copyright 2026 Jo Brunner
// SPDX-License-Identifier: Apache-2.0
//
// Derived from libtiff's CCITT fax codec (tif_fax3.c, tif_fax3.h,
// mkg3states.c), translated to Go.
// Copyright (c) 1990-1997 Sam Leffler
// Copyright (c) 1991-1997 Silicon Graphics, Inc.
// Used under the libtiff license, see LICENSES/libtiff.txt.

// Package ccitt decodes the CCITT bilevel compressions used in TIFF:
//
//   - Compression=2 (CCITT RLE, Modified Huffman, 1D, no EOLs, rows byte aligned)
//   - Compression=32771 (CCITT RLE with rows aligned to 16-bit words, "RLEW")
//   - Compression=3 (CCITT T.4 / Group 3 fax, 1D or 2D according to T4Options)
//   - Compression=4 (CCITT T.6 / Group 4 fax)
//
// The decoder is a faithful port of the decoder in libtiff 4.7.1/4.7.2
// (tif_fax3.c, tif_fax3.h, mkg3states.c): the same state tables, the same EOL
// synchronisation (including the "G3 without EOL" fallback added in 4.7.1),
// the same error recovery and the same run-array clean-up rules. A call to
// Decode corresponds to one TIFFReadEncodedStrip/TIFFReadEncodedTile call,
// which is how GDAL reads CCITT data, so for any input, valid or damaged, the
// output equals the samples GDAL returns. Deliberate differences:
//
//   - RLEW (32771): rows are aligned to 16-bit boundaries relative to the
//     strip start, as written by libtiff's encoder. libtiff's decoder gets
//     this wrong whenever its look-ahead already fetched the byte after a
//     row (it cannot read back its own RLEW output); we follow the spec.
//   - Rows libtiff never reaches (after an early end of data) and the
//     padding bits after the last pixel of a row are left untouched by
//     libtiff; here they are set to 0 (white).
//   - libtiff keeps the "G3 without EOL" mode for the following strips of
//     the image; Decode is stateless, see Options.G3NoEOL and ErrNoEOL.
//
// # Bit semantics
//
// The output is packed 1 bit per pixel, MSB first, each row padded to a whole
// byte. A white run (in the CCITT code sense) produces 0 bits, a black run
// produces 1 bits. This is independent of PhotometricInterpretation: libtiff
// does not look at the photometric tag when decoding (and neither does GDAL
// afterwards), so the decoded bits are the raw TIFF sample values.
//
//   - PhotometricInterpretation=0 (MinIsWhite, the normal case for fax data):
//     sample 0 = white, 1 = black. Code-white maps to visual white.
//   - PhotometricInterpretation=1 (MinIsBlack, e.g. what GDAL writes by
//     default): sample 0 = black, 1 = white. Code-white (bit 0) is then
//     displayed as black. The samples are still exactly the decoded bits.
//
// A TIFF reader must therefore use the decoded bits as sample values without
// any inversion, whatever the photometric interpretation; the photometric
// tag only matters for rendering (exactly like uncompressed 1-bit data).
// Padding bits after the last pixel of each row are 0.
//
// # Errors and tolerance
//
// Decode always writes all rows*((width+7)/8) bytes of dst unless it returns
// an argument error (ErrInvalidArgument). Problems in the compressed data are
// reported with errors wrapping one of the "soft" sentinels below; in that
// case dst holds exactly what libtiff produces for the rows it decoded, and
// every row libtiff does not reach is white (0 bits):
//
//   - ErrTruncated: the data ended (or, for G4, an EOFB/EOL appeared) before
//     all rows were decoded. libtiff returns failure for this in RLE and G3
//     mode (GDAL then reports "TIFFReadEncodedStrip() failed" unless
//     GTIFF_IGNORE_READ_ERRORS=YES) but success for G4 when at least one row
//     was decoded ("don't error on badly-terminated strips"). Note that for
//     G3, an end of data right after an EOL makes libtiff >= 4.7.1 assume
//     data without EOLs: it restarts at the beginning of the strip without
//     EOL synchronisation and decodes into the remaining rows (ErrNoEOL is
//     reported instead of ErrTruncated then). This package does the same.
//   - ErrCorrupt: an invalid code word, a row whose length does not match
//     the width, or G3 data without EOLs (also matching ErrNoEOL). libtiff
//     only logs an error/warning for these and keeps decoding with its
//     re-synchronisation rules (which this package reproduces), or, for run
//     array overflows, aborts the strip.
//   - ErrUnsupported: an uncompressed-mode extension code was found (T4Options
//     or T6Options bit 1). Like libtiff, the rest of that row is white and
//     decoding continues with the next row.
//
// If several problems occur, the returned error matches all corresponding
// sentinels with errors.Is. A caller wanting GDAL-like behaviour treats all
// of them as warnings, except that GDAL fails the block for ErrTruncated in
// RLE/G3 mode.
package ccitt

import (
	"errors"
	"fmt"
)

// Mode selects the compression scheme.
type Mode int

const (
	// ModeRLE is TIFF Compression=2 (CCITT modified Huffman RLE).
	ModeRLE Mode = iota
	// ModeRLEW is TIFF Compression=32771 (CCITT RLE, word aligned rows).
	ModeRLEW
	// ModeG3 is TIFF Compression=3 (CCITT T.4, Group 3 fax).
	ModeG3
	// ModeG4 is TIFF Compression=4 (CCITT T.6, Group 4 fax).
	ModeG4
)

// String returns a short name of the mode.
func (m Mode) String() string {
	switch m {
	case ModeRLE:
		return "CCITT RLE"
	case ModeRLEW:
		return "CCITT RLEW"
	case ModeG3:
		return "CCITT G3"
	case ModeG4:
		return "CCITT G4"
	}
	return fmt.Sprintf("Mode(%d)", int(m))
}

// T4Options / T6Options bits.
const (
	T4Option2D           = 1 << 0 // T4Options: 2D (MR) coding may be used
	T4OptionUncompressed = 1 << 1 // T4Options: uncompressed mode may be used
	T4OptionFillBits     = 1 << 2 // T4Options: fill bits before EOLs (byte aligned EOLs)
	T6OptionUncompressed = 1 << 1 // T6Options: uncompressed mode may be used
)

// Options carries the TIFF tags that influence decoding.
//
// Like libtiff, only T4Options bit 0 (2D coding) changes the decoding. Fill
// bits before EOLs (bit 2) are always tolerated, and uncompressed mode
// (T4Options/T6Options bit 1) is not supported: its extension code is
// reported as ErrUnsupported when it is actually encountered.
type Options struct {
	T4Options uint32 // TIFF tag 292, used for ModeG3
	T6Options uint32 // TIFF tag 293 (informational only)
	LSBFirst  bool   // FillOrder (tag 266) == 2

	// G3NoEOL makes ModeG3 decode without EOL synchronisation from the
	// start (libtiff's FAXMODE_NOEOL). libtiff sets this mode itself when
	// it detects G3 data without EOLs (see ErrNoEOL) and keeps it for all
	// strips/tiles of the image decoded afterwards; a caller wanting the
	// identical behaviour sets G3NoEOL for the following strips once
	// Decode returned an error matching ErrNoEOL.
	G3NoEOL bool
}

// Sentinel errors. See the package documentation.
var (
	ErrTruncated       = errors.New("ccitt: premature end of data")
	ErrCorrupt         = errors.New("ccitt: corrupt data")
	ErrUnsupported     = errors.New("ccitt: uncompressed mode is not supported")
	ErrInvalidArgument = errors.New("ccitt: invalid argument")

	// ErrNoEOL is reported (together with ErrCorrupt) when G3 data turned
	// out to have no EOL codes and decoding was restarted without EOL
	// synchronisation, like libtiff >= 4.7.1 does.
	ErrNoEOL = errors.New("ccitt: G3 data without EOL")
)

// MaxWidth is the largest supported row width in pixels.
const MaxWidth = 1 << 24

// Decode decodes one strip or tile of width x rows pixels from src into dst.
//
// dst receives the pixels packed 1 bit per pixel, MSB first, each row padded
// to a whole byte; len(dst) must be at least rows*((width+7)/8). Code-white
// pixels are 0 bits and code-black pixels are 1 bits, regardless of the
// PhotometricInterpretation (see the package documentation).
//
// For tiles, width is the tile width and rows the tile length (like libtiff,
// which decodes tiles as tile-width rows).
func Decode(dst, src []byte, width, rows int, mode Mode, opts Options) error {
	if width <= 0 || width > MaxWidth {
		return fmt.Errorf("%w: width %d", ErrInvalidArgument, width)
	}
	if rows < 0 {
		return fmt.Errorf("%w: rows %d", ErrInvalidArgument, rows)
	}
	rowBytes := (width + 7) / 8
	if rows > len(dst)/rowBytes {
		return fmt.Errorf("%w: dst too small (%d bytes for %d rows of %d bytes)", ErrInvalidArgument, len(dst), rows, rowBytes)
	}
	twoD := false
	switch mode {
	case ModeRLE, ModeRLEW:
	case ModeG3:
		twoD = opts.T4Options&T4Option2D != 0
	case ModeG4:
		twoD = true
	default:
		return fmt.Errorf("%w: mode %v", ErrInvalidArgument, mode)
	}
	if rows == 0 {
		return nil
	}

	// Run arrays sized exactly like libtiff (Fax3SetupState), so that run
	// array overflows on damaged data are detected at the same points. One
	// extra slot per array absorbs the zero run the fill routine appends.
	nruns := (width + 1 + 31) &^ 31
	if twoD {
		nruns *= 2
	}
	buf := make([]uint32, 2*(nruns+1))
	d := decoder{
		src:    src,
		bitmap: &revTab,
		noEOL:  mode == ModeG3 && opts.G3NoEOL,
		lastx:  int32(width),
		nruns:  nruns,
		cur:    buf[:nruns+1],
		ref:    buf[nruns+1:],
		rowLen: rowBytes,
	}
	if opts.LSBFirst {
		d.bitmap = &idTab
	}
	// Reference line for the first row is all white.
	d.ref[0] = uint32(width)

	var done int
	switch mode {
	case ModeRLE:
		done = d.decodeRLE(dst, rows, false)
	case ModeRLEW:
		done = d.decodeRLE(dst, rows, true)
	case ModeG3:
		if twoD {
			done = d.decodeG32D(dst, rows)
		} else {
			done = d.decodeG31D(dst, rows)
		}
	case ModeG4:
		done = d.decodeG4(dst, rows)
	}
	clear(dst[done*rowBytes : rows*rowBytes])
	if done < rows && d.truncated == nil && d.other == nil {
		d.truncated = fmt.Errorf("%w at row %d", ErrTruncated, done)
	}
	var errs []error
	for _, e := range []error{d.truncated, d.other, d.noEOLErr} {
		if e != nil {
			errs = append(errs, e)
		}
	}
	switch len(errs) {
	case 0:
		return nil
	case 1:
		return errs[0]
	}
	return errors.Join(errs...)
}

// Results of the row expanders.
const (
	rowDone  = iota // row decoded (possibly with recoverable errors)
	rowEOF          // premature end of data; runs are cleaned up
	rowFatal        // run array overflow; libtiff aborts the strip
)

// decoder holds the state of libtiff's Fax3CodecState plus the local
// variables of its decoder macros.
type decoder struct {
	src    []byte
	pos    int        // next byte of src ("cp")
	acc    uint32     // bit accumulator, first bit in bit 0 ("BitAcc")
	avail  int        // valid bits in acc ("BitsAvail")
	padded bool       // zero padding was added at the end of src
	noEOL  bool       // G3 data without EOLs detected (FAXMODE_NOEOL)
	bitmap *[256]byte // input bit reverser
	eolcnt int        // EOL seen while decoding the previous row
	lastx  int32      // row width
	nruns  int        // usable size of cur and ref
	cur    []uint32   // runs of the current row (white, black, white, ...)
	ref    []uint32   // runs of the reference row
	rowLen int        // bytes per output row

	// Per-row state.
	a0 int32 // current position in the row
	rl int32 // pending run length (make-up codes, pass mode)
	pa int   // next free slot in cur
	b1 int32 // next changing element on the reference row
	pb int   // next run in ref

	line      int
	truncated error
	other     error
	noEOLErr  error
}

func (d *decoder) note(sentinel error, what string) {
	if d.other == nil {
		d.other = fmt.Errorf("%w: %s at row %d (x=%d)", sentinel, what, d.line, d.a0)
	}
}

func (d *decoder) prematureEOF() {
	if d.truncated == nil {
		d.truncated = fmt.Errorf("%w at row %d (x=%d)", ErrTruncated, d.line, d.a0)
	}
}

// needBits8 mirrors libtiff's NeedBits8: make at least n (<= 8) bits
// available. At the end of the data, remaining bits are padded with zeros;
// false is returned only if no valid bit is left.
func (d *decoder) needBits8(n int) bool {
	if d.avail < n {
		if d.pos >= len(d.src) {
			if d.avail <= 0 {
				return false
			}
			d.avail = n
			d.padded = true
		} else {
			d.acc |= uint32(d.bitmap[d.src[d.pos]]) << uint(d.avail)
			d.pos++
			d.avail += 8
		}
	}
	return true
}

// needBits16 mirrors libtiff's NeedBits16 (n <= 16).
func (d *decoder) needBits16(n int) bool {
	if d.avail < n {
		if d.pos >= len(d.src) {
			if d.avail <= 0 {
				return false
			}
			d.avail = n
			d.padded = true
		} else {
			d.acc |= uint32(d.bitmap[d.src[d.pos]]) << uint(d.avail)
			d.pos++
			d.avail += 8
			if d.avail < n {
				if d.pos >= len(d.src) {
					d.avail = n
					d.padded = true
				} else {
					d.acc |= uint32(d.bitmap[d.src[d.pos]]) << uint(d.avail)
					d.pos++
					d.avail += 8
				}
			}
		}
	}
	return true
}

func (d *decoder) getBits(n uint) uint32 { return d.acc & (1<<n - 1) }

func (d *decoder) clrBits(n int) {
	d.avail -= n
	d.acc >>= uint(n)
}

func (d *decoder) resetRow() {
	d.a0 = 0
	d.rl = 0
	d.pa = 0
}

// setValue appends a run (SETVALUE). It returns false on run array overflow.
func (d *decoder) setValue(x int32) bool {
	if d.pa >= d.nruns {
		d.note(ErrCorrupt, "run array overflow")
		return false
	}
	d.cur[d.pa] = uint32(d.rl + x)
	d.pa++
	d.a0 += x
	d.rl = 0
	return true
}

// Results of syncEOL.
const (
	syncOK    = iota // positioned after the EOL (or EOLs are not used)
	syncEOF          // end of data while searching for the EOL
	syncRetry        // no EOL: retry the strip without EOL synchronisation
)

// syncEOL mirrors SYNC_EOL of libtiff >= 4.7.1: skip to and past the next
// EOL code (or only to its final 1 bit if the previous row already consumed
// the EOL's zeros). If the data ends while skipping the zero bits after a
// (supposed) EOL, libtiff concludes that the data has no EOLs at all, sets
// FAXMODE_NOEOL and restarts decoding without EOL synchronisation.
func (d *decoder) syncEOL() int {
	if d.noEOL {
		return syncOK
	}
	if d.eolcnt == 0 {
		for {
			if !d.needBits16(11) {
				return syncEOF
			}
			if d.getBits(11) == 0 {
				break
			}
			d.clrBits(1)
		}
	}
	for {
		if !d.needBits8(8) {
			return syncRetry
		}
		if d.getBits(8) != 0 {
			break
		}
		d.clrBits(8)
	}
	for d.getBits(1) == 0 {
		d.clrBits(1)
	}
	d.clrBits(1)
	d.eolcnt = 0
	return syncOK
}

// retryWithoutEOL mirrors the RETRY_WITHOUT_EOL path: the input is rewound
// to the start of the strip (libtiff: of the current decode call), while
// the output row position and the run arrays are kept.
func (d *decoder) retryWithoutEOL() {
	d.noEOLErr = fmt.Errorf("%w: %w at row %d, restarted without EOL synchronisation", ErrCorrupt, ErrNoEOL, d.line)
	d.noEOL = true
	d.pos, d.acc, d.avail, d.eolcnt, d.padded = 0, 0, 0, 0, false
}

// cleanupRuns mirrors CLEANUP_RUNS: make the runs of the current row add up
// to exactly lastx. Returns false on run array overflow.
func (d *decoder) cleanupRuns() bool {
	if d.rl != 0 {
		if !d.setValue(0) {
			return false
		}
	}
	if d.a0 != d.lastx {
		if d.a0 < d.lastx {
			d.note(ErrCorrupt, "premature EOL")
		} else {
			d.note(ErrCorrupt, "line length mismatch")
		}
		for d.a0 > d.lastx && d.pa > 0 {
			d.pa--
			d.a0 -= int32(d.cur[d.pa])
		}
		if d.a0 < d.lastx {
			if d.a0 < 0 {
				d.a0 = 0
			}
			if d.pa&1 != 0 {
				if !d.setValue(0) {
					return false
				}
			}
			if !d.setValue(d.lastx - d.a0) {
				return false
			}
		} else if d.a0 > d.lastx {
			if !d.setValue(d.lastx) || !d.setValue(0) {
				return false
			}
		}
	}
	return true
}

func (d *decoder) finishRow() int {
	if !d.cleanupRuns() {
		return rowFatal
	}
	return rowDone
}

func (d *decoder) finishEOF() int {
	d.prematureEOF()
	if !d.cleanupRuns() {
		return rowFatal
	}
	return rowEOF
}

// expand1D mirrors EXPAND1D: decode one row of alternating white/black
// modified Huffman runs.
func (d *decoder) expand1D() int {
	for {
	white:
		for {
			if !d.needBits16(12) {
				return d.finishEOF()
			}
			e := whiteTab[d.acc&0xfff]
			d.clrBits(int(e.width))
			switch e.state {
			case sEOL:
				d.eolcnt = 1
				return d.finishRow()
			case sTermW:
				if !d.setValue(int32(e.param)) {
					return rowFatal
				}
				break white
			case sMakeUpW, sMakeUp:
				d.a0 += int32(e.param)
				d.rl += int32(e.param)
			default:
				d.note(ErrCorrupt, "bad code word (white run)")
				return d.finishRow()
			}
		}
		if d.a0 >= d.lastx {
			return d.finishRow()
		}
	black:
		for {
			if !d.needBits16(13) {
				return d.finishEOF()
			}
			e := blackTab[d.acc&0x1fff]
			d.clrBits(int(e.width))
			switch e.state {
			case sEOL:
				d.eolcnt = 1
				return d.finishRow()
			case sTermB:
				if !d.setValue(int32(e.param)) {
					return rowFatal
				}
				break black
			case sMakeUpB, sMakeUp:
				d.a0 += int32(e.param)
				d.rl += int32(e.param)
			default:
				d.note(ErrCorrupt, "bad code word (black run)")
				return d.finishRow()
			}
		}
		if d.a0 >= d.lastx {
			return d.finishRow()
		}
		if d.pa >= 2 && d.cur[d.pa-1] == 0 && d.cur[d.pa-2] == 0 {
			d.pa -= 2
		}
	}
}

// checkB1 mirrors CHECK_b1: advance b1 past a0 on the reference line.
func (d *decoder) checkB1() bool {
	if d.pa != 0 {
		for d.b1 <= d.a0 && d.b1 < d.lastx {
			if d.pb+1 >= d.nruns {
				d.note(ErrCorrupt, "reference run array overflow")
				return false
			}
			d.b1 = int32(uint32(d.b1) + d.ref[d.pb] + d.ref[d.pb+1])
			d.pb += 2
		}
	}
	return true
}

// Results of hrun.
const (
	hrunOK = iota
	hrunEOF
	hrunBad
	hrunFatal
)

// hrun decodes one white (black=false) or black run of horizontal mode.
func (d *decoder) hrun(black bool) int {
	for {
		var e tabEnt
		if black {
			if !d.needBits16(13) {
				return hrunEOF
			}
			e = blackTab[d.acc&0x1fff]
		} else {
			if !d.needBits16(12) {
				return hrunEOF
			}
			e = whiteTab[d.acc&0xfff]
		}
		d.clrBits(int(e.width))
		switch e.state {
		case sTermW, sTermB:
			if (e.state == sTermB) != black {
				return hrunBad
			}
			if !d.setValue(int32(e.param)) {
				return hrunFatal
			}
			return hrunOK
		case sMakeUpW, sMakeUpB, sMakeUp:
			if e.state == sMakeUpW && black || e.state == sMakeUpB && !black {
				return hrunBad
			}
			d.a0 += int32(e.param)
			d.rl += int32(e.param)
		default:
			return hrunBad
		}
	}
}

// expand2D mirrors EXPAND2D: decode one row of 2D (MR/MMR) codes against
// the reference row.
func (d *decoder) expand2D() int {
	for d.a0 < d.lastx {
		if d.pa >= d.nruns {
			d.note(ErrCorrupt, "run array overflow")
			return rowFatal
		}
		if !d.needBits8(7) {
			return d.finishEOF()
		}
		e := mainTab[d.acc&0x7f]
		d.clrBits(int(e.width))
		switch e.state {
		case sPass:
			if !d.checkB1() {
				return rowFatal
			}
			if d.pb+1 >= d.nruns {
				d.note(ErrCorrupt, "reference run array overflow")
				return rowFatal
			}
			d.b1 = int32(uint32(d.b1) + d.ref[d.pb])
			d.pb++
			d.rl += d.b1 - d.a0
			d.a0 = d.b1
			d.b1 = int32(uint32(d.b1) + d.ref[d.pb])
			d.pb++
		case sHoriz:
			first := d.pa&1 != 0 // odd number of runs: next run is black
			for i := range 2 {
				switch d.hrun(first == (i == 0)) {
				case hrunEOF:
					return d.finishEOF()
				case hrunBad:
					d.note(ErrCorrupt, "bad code word (horizontal mode)")
					return d.finishRow()
				case hrunFatal:
					return rowFatal
				}
			}
			if !d.checkB1() {
				return rowFatal
			}
		case sV0, sVR:
			if !d.checkB1() {
				return rowFatal
			}
			if !d.setValue(d.b1 - d.a0 + int32(e.param)) {
				return rowFatal
			}
			if d.pb >= d.nruns {
				d.note(ErrCorrupt, "reference run array overflow")
				return rowFatal
			}
			d.b1 = int32(uint32(d.b1) + d.ref[d.pb])
			d.pb++
		case sVL:
			if !d.checkB1() {
				return rowFatal
			}
			if d.b1 < d.a0+int32(e.param) || d.pb <= 0 {
				d.note(ErrCorrupt, "bad vertical code")
				return d.finishRow()
			}
			if !d.setValue(d.b1 - d.a0 - int32(e.param)) {
				return rowFatal
			}
			d.pb--
			d.b1 = int32(uint32(d.b1) - d.ref[d.pb])
		case sExt:
			d.cur[d.pa] = uint32(d.lastx - d.a0)
			d.pa++
			d.note(ErrUnsupported, "uncompressed data")
			return d.finishRow()
		case sEOL:
			d.cur[d.pa] = uint32(d.lastx - d.a0)
			d.pa++
			if !d.needBits8(4) {
				return d.finishEOF()
			}
			if d.getBits(4) != 0 {
				d.note(ErrCorrupt, "bad EOL")
			}
			d.clrBits(4)
			d.eolcnt = 1
			return d.finishRow()
		default:
			d.note(ErrCorrupt, "bad code word")
			return d.finishRow()
		}
	}
	if d.rl != 0 {
		if d.rl+d.a0 < d.lastx {
			// expect a final V0
			if !d.needBits8(1) {
				return d.finishEOF()
			}
			if d.getBits(1) == 0 {
				d.note(ErrCorrupt, "bad code word")
				return d.finishRow()
			}
			d.clrBits(1)
		}
		if !d.setValue(0) {
			return rowFatal
		}
	}
	return d.finishRow()
}

// fill mirrors _TIFFFax3fillruns: paint the runs of the current row into
// row (white runs 0, black runs 1). Like libtiff it clamps (and stores back)
// runs that exceed the row, which matters for the next reference line.
func (d *decoder) fill(row []byte) {
	n := d.pa
	if n&1 != 0 {
		d.cur[n] = 0
		n++
	}
	clear(row)
	lastx := uint32(d.lastx)
	x := uint32(0)
	for i := 0; i+1 < n; i += 2 {
		run := d.cur[i]
		if x+run > lastx || run > lastx {
			run = lastx - x
			d.cur[i] = run
		}
		x += run
		run = d.cur[i+1]
		if x+run > lastx || run > lastx {
			run = lastx - x
			d.cur[i+1] = run
		}
		if run != 0 {
			setBits(row, x, x+run)
			x += run
		}
	}
}

// setBits sets the bits [x0, x1) of row (MSB first). x0 < x1.
func setBits(row []byte, x0, x1 uint32) {
	i0 := x0 >> 3
	i1 := (x1 - 1) >> 3
	m0 := byte(0xff) >> (x0 & 7)
	m1 := byte(0xff) << (7 - (x1-1)&7)
	if i0 == i1 {
		row[i0] |= m0 & m1
		return
	}
	row[i0] |= m0
	for i := i0 + 1; i < i1; i++ {
		row[i] = 0xff
	}
	row[i1] |= m1
}

func (d *decoder) row(dst []byte, line int) []byte {
	return dst[line*d.rowLen : (line+1)*d.rowLen]
}

// decodeRLE mirrors Fax3DecodeRLE. It returns the number of rows written.
func (d *decoder) decodeRLE(dst []byte, rows int, wordAlign bool) int {
	for d.line = 0; d.line < rows; d.line++ {
		d.resetRow()
		res := d.expand1D()
		if res == rowFatal {
			return d.line
		}
		d.fill(d.row(dst, d.line))
		if res == rowEOF {
			return d.line + 1
		}
		if wordAlign {
			// The next row starts at the next even byte offset of the
			// strip (this is what libtiff's RLEW encoder writes). NOTE:
			// libtiff 4.7's decoder instead drops avail%16 accumulator
			// bits, which skips one byte too many or too few whenever the
			// look-ahead already fetched the byte after the row, so it
			// cannot read back its own RLEW output. We deliberately follow
			// the specification and libtiff's encoder here.
			consumed := d.pos*8 - d.avail // stream bits consumed so far
			if d.padded || consumed < 0 {
				d.pos = len(d.src)
			} else {
				next := (consumed + 15) / 16 * 2
				d.pos = min(next, len(d.src))
			}
			d.acc, d.avail = 0, 0
		} else {
			d.clrBits(d.avail & 7)
		}
	}
	return rows
}

// decodeG31D mirrors Fax3Decode1D.
func (d *decoder) decodeG31D(dst []byte, rows int) int {
	for d.line = 0; d.line < rows; {
		d.resetRow()
		switch d.syncEOL() {
		case syncEOF:
			if !d.cleanupRuns() {
				return d.line
			}
			d.fill(d.row(dst, d.line))
			d.prematureEOF()
			return d.line + 1
		case syncRetry:
			d.retryWithoutEOL()
			continue
		}
		res := d.expand1D()
		if res == rowFatal {
			return d.line
		}
		d.fill(d.row(dst, d.line))
		if res == rowEOF {
			return d.line + 1
		}
		d.line++
	}
	return rows
}

// decodeG32D mirrors Fax3Decode2D.
func (d *decoder) decodeG32D(dst []byte, rows int) int {
	for d.line = 0; d.line < rows; {
		d.resetRow()
		sync := d.syncEOL()
		if sync == syncRetry {
			d.retryWithoutEOL()
			continue
		}
		if sync == syncEOF || !d.needBits8(1) {
			if !d.cleanupRuns() {
				return d.line
			}
			d.fill(d.row(dst, d.line))
			d.prematureEOF()
			return d.line + 1
		}
		is1D := d.getBits(1) != 0 // 1D/2D tag bit
		d.clrBits(1)
		d.b1 = int32(d.ref[0])
		d.pb = 1
		var res int
		if is1D {
			res = d.expand1D()
		} else {
			res = d.expand2D()
		}
		if res == rowFatal {
			return d.line
		}
		d.fill(d.row(dst, d.line))
		if res == rowEOF {
			return d.line + 1
		}
		if d.pa < d.nruns {
			d.setValue(0) // imaginary change for reference
		}
		d.cur, d.ref = d.ref, d.cur
		d.line++
	}
	return rows
}

// decodeG4 mirrors Fax4Decode.
func (d *decoder) decodeG4(dst []byte, rows int) int {
	for d.line = 0; d.line < rows; d.line++ {
		d.resetRow()
		d.b1 = int32(d.ref[0])
		d.pb = 1
		res := d.expand2D()
		if res == rowFatal {
			return d.line
		}
		if res == rowEOF || d.eolcnt != 0 {
			// End of data or EOFB: libtiff paints this row and stops
			// (reporting success if at least one row was decoded before).
			d.fill(d.row(dst, d.line))
			if d.truncated == nil {
				d.truncated = fmt.Errorf("%w: end of G4 data (EOFB) at row %d", ErrTruncated, d.line)
			}
			return d.line + 1
		}
		d.fill(d.row(dst, d.line))
		if !d.setValue(0) { // imaginary change for reference
			return d.line + 1
		}
		d.cur, d.ref = d.ref, d.cur
	}
	return rows
}
