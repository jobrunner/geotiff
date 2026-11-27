package geotiff

import (
	"context"
	"fmt"

	"github.com/jobrunner/geotiff/source"
)

// WithHTTPOptions configures the HTTP source used by OpenURL.
func WithHTTPOptions(h source.HTTPOptions) Option {
	return func(o *options) { o.httpOpts = &h }
}

// OpenURL opens a remote (Cloud Optimized) GeoTIFF over HTTP range requests.
// Only the header and the blocks that are actually read are transferred.
// Close releases the source's block cache.
func OpenURL(ctx context.Context, url string, opts ...Option) (*Dataset, error) {
	var o options
	for _, fn := range opts {
		fn(&o)
	}
	src, err := source.NewHTTP(ctx, url, o.httpOpts)
	if err != nil {
		return nil, err
	}
	ds, err := Open(ctx, src, src.Size(), opts...)
	if err != nil {
		_ = src.Close()
		return nil, fmt.Errorf("%s: %w", url, err)
	}
	ds.closer = src
	return ds, nil
}
