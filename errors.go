package geotiff

import "errors"

var (
	// ErrFormat reports a malformed or truncated TIFF file.
	ErrFormat = errors.New("geotiff: invalid format")
	// ErrUnsupported reports a valid TIFF feature this package cannot decode,
	// for example a compression scheme without a registered decoder.
	ErrUnsupported = errors.New("geotiff: unsupported feature")
	// ErrNoGeoreference reports that a dataset has no affine georeferencing,
	// so map coordinates cannot be converted to pixels.
	ErrNoGeoreference = errors.New("geotiff: no georeferencing")
	// ErrClosed is returned when a closed dataset is used.
	ErrClosed = errors.New("geotiff: dataset closed")
	// ErrTooLarge reports an operation whose memory need exceeds its budget
	// (see WithMaxOperationBytes), including sizes whose computation would
	// overflow, blocks and decoder scratch above the block limit (see
	// WithMaxBlockBytes), and files whose directories exceed the read budget
	// of Open.
	ErrTooLarge = errors.New("geotiff: operation exceeds memory budget")
)
