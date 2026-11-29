package codec

import (
	"errors"
	"strings"

	"github.com/jobrunner/geotiff/internal/ccitt"
)

func init() {
	Register(CCITTRLE, decodeCCITT)
	Register(CCITTRLEW, decodeCCITT)
	Register(CCITTFax3, decodeCCITT)
	Register(CCITTFax4, decodeCCITT)
}

// decodeCCITT decodes bilevel fax data. White runs become 0 bits and black
// runs 1 bits regardless of the photometric interpretation, matching
// libtiff and GDAL. Damaged data is decoded as far as possible (libtiff
// style resynchronisation) and reported in p.Recovered; only invalid
// arguments are errors. FillOrder is handled by the caller, which reverses
// the bits beforehand.
func decodeCCITT(dst, src []byte, p *Params) error {
	if p.BitsPerSample != 1 || p.SamplesPerPixel != 1 {
		return corrupt("ccitt", "%d samples of %d bits", p.SamplesPerPixel, p.BitsPerSample)
	}
	var mode ccitt.Mode
	switch p.Compression {
	case CCITTRLE:
		mode = ccitt.ModeRLE
	case CCITTRLEW:
		mode = ccitt.ModeRLEW
	case CCITTFax3:
		mode = ccitt.ModeG3
	default:
		mode = ccitt.ModeG4
	}
	opts := ccitt.Options{T4Options: p.T4Options, T6Options: p.T6Options}
	err := ccitt.Decode(dst, src, p.Width, p.Height, mode, opts)
	switch {
	case errors.Is(err, ccitt.ErrInvalidArgument):
		return corrupt("ccitt", "%v", err)
	case err != nil:
		// Several problems are joined with newlines.
		p.recovered("%s, rows decoded as far as possible", strings.ReplaceAll(err.Error(), "\n", "; "))
	}
	return nil
}
