# Contributing

Thank you for your interest in improving geotiff.

## Reporting problems

Open an issue with the file (or a link to it) and the output you expected.
`gdalinfo -checksum file.tif` from GDAL is a good reference for what a file
should decode to. Security issues are reported privately, see
[SECURITY.md](SECURITY.md).

## Changes

- Run `gofmt`, `go vet ./...` and `go test ./...` before submitting; changes
  to the decoding pipeline should also pass `go test -race ./...`.
- New features need tests. Decoding changes are verified against GDAL: add a
  case to `testdata/gen.py` and regenerate the corpus with
  `python3 -I testdata/gen.py` (requires GDAL 3.11 or later).
- Write code, comments and documentation in English.

## Code derived from other projects

The library must stay free of cgo and bindings to C, C++ or Rust. Code that
is translated from or closely follows another project's source must keep that
project's license: add a header comment naming the origin, copyright and
license (see `crs/sterea.go` for an example), list it in [NOTICE](NOTICE)
and add the license text to [LICENSES](LICENSES).

## License

By contributing you agree that your contributions are licensed under the
[Apache License 2.0](LICENSE).
