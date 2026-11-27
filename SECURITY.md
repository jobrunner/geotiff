# Security policy

geotiff parses files that often come from untrusted sources, so bugs that
let a crafted file crash a process, hang it or make it allocate excessive
memory are treated as security issues.

## Reporting a vulnerability

Please do not open a public issue. Report vulnerabilities privately through
GitHub: open the repository's **Security** tab and choose **Report a
vulnerability**. Include a sample file or a minimal reproducer if you can.

## Scope

In scope: the packages of this module and the command line tool. The example
applications in `examples/` are demonstrations and not hardened for
production use.

## Hardening built into the library

- All offsets, counts and sizes read from a file are validated against the
  file size and against limits before memory is allocated.
- `WithMaxBlockSize` bounds the size of a single strip or tile (default
  256 MiB); window reads and polygon queries have their own limits.
- Every read accepts a `context.Context`, so servers can bound the time spent
  on a request.
- The decoding pipeline and the individual codecs are covered by fuzz tests
  (`go test -fuzz`).
