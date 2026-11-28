# png

[woozymasta/png] is a drop-in replacement for Go's [`image/png`][image/png],
with the same API and faster PNG encoding and decoding.

Higher throughput, fewer allocations, and compression ratios
comparable to the standard library, with no loss of image quality.

Optimized pixel processing, SIMD acceleration, and an efficient DEFLATE backend.

![Performance comparison with Go image/png](benchmarks.svg)

## Performance

Benchmarks compare this implementation against the standard library
using identical inputs, equivalent compression settings, and the same toolchain.

* AMD Ryzen 9 5950X, amd64.
* `GOMAXPROCS=32`.
* 20 benchmark scenarios, six samples per scenario.
* Median execution time, with comparisons via [`benchstat`][benchstat].

The default DEFLATE compression level is 6, matching Go's standard library.
Compression ratios are comparable, although output sizes
may vary depending on image content and the DEFLATE implementation.
Both implementations produce lossless, standards-compliant PNG files.

## What's faster

### Compression

Uses [klauspost/compress/zlib] instead of [`compress/zlib`][compress/zlib],
maintaining compatibility with standard PNG and zlib streams.

### Direct pixel access

Specialized encoding and decoding paths operate directly
on image pixel buffers, avoiding per-pixel interface calls,
color conversions, and temporary allocations where possible.

Covers packed palettes, grayscale, truecolor, alpha channels,
and 16-bit color types.

### 16-bit color types

Specialized paths for `Gray16`, `RGBA64`, and `NRGBA64`,
including partially transparent premultiplied RGBA64 images.

Direct row processing eliminates per-pixel allocations
in specialized encoding paths and avoids unnecessary conversions
during decoding.

### PNG filters

Specialized Paeth reconstruction for 1, 3, and 4 bytes per pixel,
with optimized scalar filter processing.

### SIMD (amd64)

Assembly kernels generated with [avo],
with pure-Go fallbacks on other architectures and under the `purego` build tag.

* SSE2: Up filter reconstruction and residual scoring.
* SSSE3: RGB/RGBA pixel conversion.

[woozymasta/png]: https://pkg.go.dev/github.com/woozymasta/png
[image/png]: https://pkg.go.dev/image/png
[compress/zlib]: https://pkg.go.dev/compress/zlib
[klauspost/compress/zlib]: https://pkg.go.dev/github.com/klauspost/compress/zlib
[avo]: https://github.com/mmcloughlin/avo
[benchstat]: https://pkg.go.dev/golang.org/x/perf/cmd/benchstat
