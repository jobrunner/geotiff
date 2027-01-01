#!/usr/bin/env python3
"""Generate the CCITT test corpus for internal/ccitt.

Usage: python3 -I gen.py <srcdir> [--out DIR]

<srcdir> must contain the upstream files fetched by gen.sh. Writes the test
TIFF files and manifest.json into DIR (default: this directory). Requires
tiffcp and tiffset (libtiff) and gdal_translate (GDAL) on PATH.

For every test file the expected result is the SHA-256 of the whole image as
libtiff decodes it (tiffcp -c none), packed 1 bit per pixel, MSB first, rows
padded to whole bytes. For every file it is additionally verified that GDAL
returns exactly these bits as sample values (gdal_translate -of ENVI), which
documents that neither library inverts anything for MinIsWhite/MinIsBlack.
"""

import argparse
import hashlib
import json
import os
import shutil
import struct
import subprocess
import tempfile

# ----------------------------------------------------------------------------
# Minimal TIFF reader (classic TIFF, first IFD).


def read_ifd(path):
    data = open(path, "rb").read()
    bo = {b"II": "<", b"MM": ">"}[data[:2]]
    (magic,) = struct.unpack(bo + "H", data[2:4])
    assert magic == 42, "BigTIFF not supported"
    (off,) = struct.unpack(bo + "I", data[4:8])
    (n,) = struct.unpack(bo + "H", data[off : off + 2])
    sizes = {1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 6: 1, 7: 1, 8: 2, 9: 4, 10: 8, 11: 4, 12: 8}
    fmts = {1: "B", 3: "H", 4: "I", 6: "b", 8: "h", 9: "i"}
    tags = {}
    for i in range(n):
        e = off + 2 + 12 * i
        tag, typ, cnt = struct.unpack(bo + "HHI", data[e : e + 8])
        sz = sizes.get(typ, 1) * cnt
        voff = e + 8 if sz <= 4 else struct.unpack(bo + "I", data[e + 8 : e + 12])[0]
        if typ in fmts:
            tags[tag] = list(struct.unpack(bo + fmts[typ] * cnt, data[voff : voff + sz]))
    return data, tags


def packed_image(path):
    """Return the packed bitmap of an uncompressed, striped, MSB-first file."""
    data, t = read_ifd(path)
    assert t[259][0] == 1 and t.get(266, [1])[0] == 1 and t[258][0] == 1
    w, h = t[256][0], t[257][0]
    rb = (w + 7) // 8
    out = b"".join(data[o : o + c] for o, c in zip(t[273], t[279]))
    return out[: rb * h], w, h


def pack_bytes(vals, w, h):
    """Pack one-byte-per-pixel 0/1 values into MSB-first rows."""
    rb = (w + 7) // 8
    out = bytearray(rb * h)
    for y in range(h):
        row = vals[y * w : (y + 1) * w]
        for x, v in enumerate(row):
            if v:
                out[y * rb + (x >> 3)] |= 0x80 >> (x & 7)
    return bytes(out)


def run(*args):
    subprocess.run(args, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


# ----------------------------------------------------------------------------
# Minimal TIFF writer (used for synthetic bases and hand-made RLEW files).


def write_tiff(path, w, h, strips, compression, photometric=0, rows_per_strip=None, data_align=2):
    """Write a little-endian TIFF. strips: list of byte strings."""
    if rows_per_strip is None:
        rows_per_strip = h
    body = bytearray(b"II*\x00\x00\x00\x00\x00")
    offsets = []
    for s in strips:
        while len(body) % data_align:
            body += b"\x00"
        offsets.append(len(body))
        body += s
    while len(body) % 2:
        body += b"\x00"
    ns = len(strips)
    extra = bytearray()
    entries = []

    def ent(tag, typ, vals):
        fmt = {3: "H", 4: "I"}[typ]
        raw = struct.pack("<" + fmt * len(vals), *vals)
        entries.append((tag, typ, len(vals), raw))

    ent(256, 4, [w])
    ent(257, 4, [h])
    ent(258, 3, [1])
    ent(259, 3, [compression])
    ent(262, 3, [photometric])
    ent(273, 4, offsets)
    ent(277, 3, [1])
    ent(278, 4, [rows_per_strip])
    ent(279, 4, [len(s) for s in strips])
    ifd_off = len(body)
    extra_off = ifd_off + 2 + 12 * len(entries) + 4
    ifd = bytearray(struct.pack("<H", len(entries)))
    for tag, typ, cnt, raw in entries:
        if len(raw) <= 4:
            ifd += struct.pack("<HHI", tag, typ, cnt) + raw.ljust(4, b"\x00")
        else:
            ifd += struct.pack("<HHII", tag, typ, cnt, extra_off + len(extra))
            extra += raw
    ifd += b"\x00\x00\x00\x00"
    body[4:8] = struct.pack("<I", ifd_off)
    open(path, "wb").write(bytes(body + ifd + extra))


# Modified Huffman codes (ITU-T T.4) as MSB-first bit strings.
TERM_W = (
    "00110101 000111 0111 1000 1011 1100 1110 1111 10011 10100 00111 01000 001000 "
    "000011 110100 110101 101010 101011 0100111 0001100 0001000 0010111 0000011 "
    "0000100 0101000 0101011 0010011 0100100 0011000 00000010 00000011 00011010 "
    "00011011 00010010 00010011 00010100 00010101 00010110 00010111 00101000 "
    "00101001 00101010 00101011 00101100 00101101 00000100 00000101 00001010 "
    "00001011 01010010 01010011 01010100 01010101 00100100 00100101 01011000 "
    "01011001 01011010 01011011 01001010 01001011 00110010 00110011 00110100"
).split()
TERM_B = (
    "0000110111 010 11 10 011 0011 0010 00011 000101 000100 0000100 0000101 "
    "0000111 00000100 00000111 000011000 0000010111 0000011000 0000001000 "
    "00001100111 00001101000 00001101100 00000110111 00000101000 00000010111 "
    "00000011000 000011001010 000011001011 000011001100 000011001101 "
    "000001101000 000001101001 000001101010 000001101011 000011010010 "
    "000011010011 000011010100 000011010101 000011010110 000011010111 "
    "000001101100 000001101101 000011011010 000011011011 000001010100 "
    "000001010101 000001010110 000001010111 000001100100 000001100101 "
    "000001010010 000001010011 000000100100 000000110111 000000111000 "
    "000000100111 000000101000 000001011000 000001011001 000000101011 "
    "000000101100 000001011010 000001100110 000001100111"
).split()
MAKEUP_W = (
    "11011 10010 010111 0110111 00110110 00110111 01100100 01100101 01101000 "
    "01100111 011001100 011001101 011010010 011010011 011010100 011010101 "
    "011010110 011010111 011011000 011011001 011011010 011011011 010011000 "
    "010011001 010011010 011000 010011011"
).split()
MAKEUP_B = (
    "0000001111 000011001000 000011001001 000001011011 000000110011 "
    "000000110100 000000110101 0000001101100 0000001101101 0000001001010 "
    "0000001001011 0000001001100 0000001001101 0000001110010 0000001110011 "
    "0000001110100 0000001110101 0000001110110 0000001110111 0000001010010 "
    "0000001010011 0000001010100 0000001010101 0000001011010 0000001011011 "
    "0000001100100 0000001100101"
).split()
MAKEUP_X = (
    "00000001000 00000001100 00000001101 000000010010 000000010011 000000010100 "
    "000000010101 000000010110 000000010111 000000011100 000000011101 "
    "000000011110 000000011111"
).split()
assert len(TERM_W) == 64 and len(TERM_B) == 64 and len(MAKEUP_W) == 27 and len(MAKEUP_B) == 27


def mh_run(run, black):
    term, makeup = (TERM_B, MAKEUP_B) if black else (TERM_W, MAKEUP_W)
    out = ""
    while run >= 2560:
        out += MAKEUP_X[-1]
        run -= 2560
    if run >= 64:
        m = run // 64
        out += makeup[m - 1] if m <= 27 else MAKEUP_X[m - 28]
        run -= m * 64
    return out + term[run]


def mh_row(bits_row, w):
    out = ""
    x, black = 0, False
    while x < w:
        n = 0
        while x + n < w and bool((bits_row[(x + n) >> 3] >> (7 - ((x + n) & 7))) & 1) == black:
            n += 1
        out += mh_run(n, black)
        x += n
        black = not black
    return out


def encode_rle(img, w, h, word):
    """Encode CCITT RLE (byte aligned) or RLEW (16-bit aligned rows)."""
    rb = (w + 7) // 8
    bits = ""
    for y in range(h):
        bits += mh_row(img[y * rb : (y + 1) * rb], w)
        align = 16 if word else 8
        bits += "0" * (-len(bits) % align)
    return bytes(int(bits[i : i + 8], 2) for i in range(0, len(bits), 8))


# ----------------------------------------------------------------------------
# Synthetic base image: odd width and runs longer than 2560 (several
# extended make-up codes), mixed with fine structure.


def synthetic(w=6007, h=48):
    rb = (w + 7) // 8
    img = bytearray(rb * h)
    seed = 12345

    def setpx(x, y):
        img[y * rb + (x >> 3)] |= 0x80 >> (x & 7)

    for y in range(h):
        if y % 12 == 0:
            for x in range(w):  # full black row
                setpx(x, y)
        elif y % 12 in (1, 2):
            for x in range(10, 10 + 2600 + 37 * y):  # long black run
                setpx(x, y)
            for x in range(w - 5 - 3000 + y, w - 5):
                setpx(x, y)
        elif y % 12 in (3, 4, 5):
            for x in range(y, w, 7 + y % 5):  # vertical-ish stripes
                setpx(x, y)
                if x + 1 < w:
                    setpx(x + 1, y)
        else:
            for _ in range(60):  # sparse noise
                seed = (seed * 1103515245 + 12345) & 0x7FFFFFFF
                x = seed % w
                for k in range(seed % 9):
                    if x + k < w:
                        setpx(x + k, y)
            setpx(w - 1, y)
    return bytes(img), w, h


# ----------------------------------------------------------------------------


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("src", help="directory with the upstream files fetched by gen.sh")
    ap.add_argument("--out", default=os.path.dirname(os.path.abspath(__file__)),
                    help="output directory (default: %(default)s)")
    args = ap.parse_args()
    src, out = args.src, args.out
    tmp = tempfile.mkdtemp()
    manifest = []

    def ref(path):
        """libtiff decoding of path, packed MSB first."""
        p = os.path.join(tmp, "ref.tif")
        if os.path.exists(p):
            os.remove(p)
        run("tiffcp", "-s", "-c", "none", "-f", "msb2lsb", "-r", "1000000", path, p)
        return packed_image(p)

    def gdal_bits(path, w, h):
        p = os.path.join(tmp, "gdal.bin")
        run("gdal_translate", "-q", "-of", "ENVI", "-ot", "Byte", path, p)
        vals = open(p, "rb").read()
        assert len(vals) == w * h
        assert set(vals) <= {0, 1}, set(vals)
        return pack_bytes(vals, w, h)

    def add(name, note, expected=None, gdal_only=False, soft_error=False):
        path = os.path.join(out, name)
        _, t = read_ifd(path)
        if gdal_only:
            w, h = t[256][0], t[257][0]
            try:
                img = gdal_bits(path, w, h)
            except subprocess.CalledProcessError:
                # libtiff reported failure, GDAL refuses the block.
                print(f"{name}: GDAL fails to read it, not used")
                os.remove(path)
                return
        elif expected is None:
            img, w, h = ref(path)
            g = gdal_bits(path, w, h)
            if g != img:
                raise SystemExit(f"{name}: GDAL and libtiff disagree")
        else:
            img, w, h = expected, t[256][0], t[257][0]
        manifest.append(
            {
                "file": name,
                "width": w,
                "height": h,
                "compression": t[259][0],
                "t4options": t.get(292, [0])[0],
                "fillorder": t.get(266, [1])[0],
                "photometric": t[262][0],
                "tiled": 322 in t,
                "sha256": hashlib.sha256(img).hexdigest(),
                "soft_error": soft_error,
                "note": note,
            }
        )
        print(f"{name}: {w}x{h} comp={t[259][0]} ok")

    def tcp(srcpath, name, *opts):
        run("tiffcp", *opts, srcpath, os.path.join(out, name))

    # -- Upstream files, used as-is.
    upstream = {
        "fax2d.tif": "libtiff pics-3.8.0: real fax, G3 (T4Options=4: 1D, fill bits), FillOrder=2",
        "g3test.tif": "libtiff pics-3.8.0: real fax, G3 1D, FillOrder=2 (fax2tiff)",
        "testfax4.tiff": "libtiff test/images: G4, 2453x3369 (ImageGear)",
        "testfax3_bug_513.tiff": "libtiff test/images: G3 1D regression file (bug 513)",
        "bw-gopher_ccittGroup3.tiff": "golang.org/x/image/tiff testdata: G3",
        "bw-gopher_ccittGroup4.tiff": "golang.org/x/image/tiff testdata: G4",
    }
    for name, note in upstream.items():
        shutil.copyfile(os.path.join(src, name), os.path.join(out, name))
        add(name, note)

    # -- Base images (uncompressed, MinIsWhite, MSB first).
    fax = os.path.join(tmp, "fax.tif")
    run("tiffcp", "-c", "none", "-f", "msb2lsb", os.path.join(src, "fax2d.tif"), fax)
    small = os.path.join(src, "miniswhite-1c-1b.tiff")  # 157x151
    syn = os.path.join(tmp, "syn.tif")
    simg, sw, sh = synthetic()
    write_tiff(syn, sw, sh, [simg], 1)

    # -- libtiff (tiffcp) variants.
    tcp(fax, "fax-g3-1d.tif", "-c", "g3:1d")
    tcp(fax, "fax-g3-1d-fill-lsb.tif", "-c", "g3:1d:fill", "-f", "lsb2msb")
    tcp(fax, "fax-g3-2d.tif", "-c", "g3:2d")
    tcp(fax, "fax-g4.tif", "-c", "g4")
    tcp(fax, "fax-g4-lsb.tif", "-c", "g4", "-f", "lsb2msb")
    tcp(fax, "fax-g4-tiled.tif", "-c", "g4", "-t", "-w", "512", "-l", "256")
    tcp(fax, "fax-g3-2d-tiled.tif", "-c", "g3:2d:fill", "-t", "-w", "256", "-l", "128")
    add("fax-g3-1d.tif", "tiffcp -c g3:1d")
    add("fax-g3-1d-fill-lsb.tif", "tiffcp -c g3:1d:fill -f lsb2msb")
    add("fax-g3-2d.tif", "tiffcp -c g3:2d")
    add("fax-g4.tif", "tiffcp -c g4")
    add("fax-g4-lsb.tif", "tiffcp -c g4 -f lsb2msb")
    add("fax-g4-tiled.tif", "tiffcp -c g4 -t -w 512 -l 256 (partial edge tiles)")
    add("fax-g3-2d-tiled.tif", "tiffcp -c g3:2d:fill -t -w 256 -l 128 (partial edge tiles)")

    tcp(small, "small-g3-1d.tif", "-c", "g3:1d")
    tcp(small, "small-g3-2d-fill-strips.tif", "-c", "g3:2d:fill", "-r", "16")
    tcp(small, "small-g4-strips.tif", "-c", "g4", "-r", "16")
    tcp(small, "small-g4-lsb.tif", "-c", "g4", "-f", "lsb2msb")
    add("small-g3-1d.tif", "157x151 (libtiff test image), tiffcp -c g3:1d")
    add("small-g3-2d-fill-strips.tif", "tiffcp -c g3:2d:fill -r 16 (10 strips)")
    add("small-g4-strips.tif", "tiffcp -c g4 -r 16 (10 strips)")
    add("small-g4-lsb.tif", "tiffcp -c g4 -f lsb2msb")

    tcp(syn, "syn-g3-1d.tif", "-c", "g3:1d")
    tcp(syn, "syn-g3-2d.tif", "-c", "g3:2d")
    tcp(syn, "syn-g4.tif", "-c", "g4")
    add("syn-g3-1d.tif", "synthetic 6007x48, runs > 2560, tiffcp -c g3:1d")
    add("syn-g3-2d.tif", "synthetic 6007x48, tiffcp -c g3:2d")
    add("syn-g4.tif", "synthetic 6007x48, tiffcp -c g4")

    # -- GDAL variants (from one-byte-per-pixel 0/1 rasters, MinIsBlack by
    #    default, so a sample value 1 is a black run in the code stream).
    for base, tag in ((small, "small"), (syn, "syn")):
        envi = os.path.join(tmp, tag + ".bin")
        run("gdal_translate", "-q", "-of", "ENVI", "-ot", "Byte", base, envi)
        for comp, cname in (("CCITTRLE", "rle"), ("CCITTFAX3", "g3"), ("CCITTFAX4", "g4")):
            name = f"gdal-{tag}-{cname}.tif"
            run("gdal_translate", "-q", "-co", "NBITS=1", "-co", "COMPRESS=" + comp, envi, os.path.join(out, name))
            add(name, f"gdal_translate -co NBITS=1 -co COMPRESS={comp} (MinIsBlack)")
    name = "gdal-small-g4-miniswhite.tif"
    run(
        "gdal_translate", "-q", "-co", "NBITS=1", "-co", "COMPRESS=CCITTFAX4", "-co", "PHOTOMETRIC=MINISWHITE",
        os.path.join(tmp, "small.bin"), os.path.join(out, name),
    )
    add(name, "gdal_translate -co NBITS=1 -co COMPRESS=CCITTFAX4 -co PHOTOMETRIC=MINISWHITE")

    # -- RLE re-encoded by libtiff with FillOrder=2.
    tcp(os.path.join(out, "gdal-small-rle.tif"), "small-rle-lsb.tif", "-f", "lsb2msb")
    add("small-rle-lsb.tif", "tiffcp -f lsb2msb of gdal-small-rle.tif (libtiff RLE encoder)")

    # -- Check that the MH encoder below reproduces libtiff's RLE encoder.
    img, w, h = ref(os.path.join(out, "gdal-small-rle.tif"))
    data, t = read_ifd(os.path.join(out, "gdal-small-rle.tif"))
    if encode_rle(img, w, h, False) != b"".join(data[o : o + c] for o, c in zip(t[273], t[279])):
        raise SystemExit("MH encoder does not match libtiff")

    # -- RLEW (32771): no common tool writes it, so encode it here with the
    #    T.4 code tables (rows padded to 16-bit words relative to the strip
    #    start, exactly like libtiff's encoder; strip data at an even file
    #    offset). libtiff 4.7's *decoder* mis-aligns such data whenever its
    #    look-ahead has already fetched the byte after a row, so the
    #    reference here is the source image, not libtiff's output.
    for base, tag, rps in ((small, "small", 151), (syn, "syn", 48), (small, "small-strips", 7)):
        img, w, h = packed_image(base) if base != syn else (simg, sw, sh)
        rb = (w + 7) // 8
        strips = []
        for y0 in range(0, h, rps):
            n = min(rps, h - y0)
            strips.append(encode_rle(img[y0 * rb : (y0 + n) * rb], w, n, True))
        name = f"rlew-{tag}.tif"
        write_tiff(os.path.join(out, name), w, h, strips, 32771, rows_per_strip=rps)
        decoded, _, _ = ref(os.path.join(out, name))
        status = "libtiff decodes it correctly" if decoded == img else "libtiff 4.7 mis-decodes it (word alignment bug)"
        add(name, f"hand-encoded RLEW, RowsPerStrip={rps}; expected = source image; {status}", expected=img)

    # -- Damaged G3/G4 data. Reference is GDAL, which decodes whole strips
    #    (TIFFReadEncodedStrip). tiffcp decodes scanline by scanline, which
    #    differs from whole-strip decoding when libtiff (>= 4.7.1) falls back
    #    to "G3 without EOL": it then rewinds the input to the start of the
    #    current decode call, i.e. the strip (GDAL) or the row (tiffcp).
    def single_strip(srcpath, tiffcp_opts):
        p = os.path.join(tmp, "single.tif")
        if os.path.exists(p):
            os.remove(p)
        run("tiffcp", *tiffcp_opts, "-r", "1000000", srcpath, p)
        data, t = read_ifd(p)
        return data[t[273][0] : t[273][0] + t[279][0]], t

    for opts, tag, comp, t4 in (
        (["-c", "g3:1d"], "g3-1d", 3, 0),
        (["-c", "g3:2d"], "g3-2d", 3, 1),
        (["-c", "g4"], "g4", 4, 0),
    ):
        strip, t = single_strip(small, opts)
        for frac in (40, 75):
            name = f"trunc-{tag}-{frac}.tif"
            write_tiff(os.path.join(out, name), t[256][0], t[257][0], [strip[: len(strip) * frac // 100]], comp)
            if t4:
                run("tiffset", "-s", "292", str(t4), os.path.join(out, name))
            add(name, f"small image, {tag}, strip truncated to {frac}% (reference: GDAL)", gdal_only=True, soft_error=True)

    # G3 without any EOL codes: 1D rows of plain MH codes, not aligned, and
    # 2D-tagged data whose rows are all 1D (tag bit 1 + MH codes).
    img, w, h = packed_image(small)
    rb = (w + 7) // 8
    for t4, tag in ((0, "1d"), (1, "2d")):
        bits = "".join(("1" if t4 else "") + mh_row(img[y * rb : (y + 1) * rb], w) for y in range(h))
        bits += "0" * (-len(bits) % 8)
        data = bytes(int(bits[i : i + 8], 2) for i in range(0, len(bits), 8))
        name = f"noeol-g3-{tag}.tif"
        write_tiff(os.path.join(out, name), w, h, [data], 3)
        if t4:
            run("tiffset", "-s", "292", str(t4), os.path.join(out, name))
        add(name, f"G3 {tag} without EOLs (libtiff >= 4.7.1 NOEOL fallback; reference: GDAL)", gdal_only=True, soft_error=True)

    with open(os.path.join(out, "manifest.json"), "w") as f:
        json.dump(manifest, f, indent=1)
        f.write("\n")
    shutil.rmtree(tmp)


if __name__ == "__main__":
    main()
