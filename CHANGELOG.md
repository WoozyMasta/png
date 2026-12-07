<!-- markdownlint-disable MD024 -->
# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog][],
and this project adheres to [Semantic Versioning][].

<!--
## Unreleased

### Added
### Changed
### Removed
-->

## [1.3.0][] - 2026-12-07

### Changed

* Encoder default compression and invalid-level fallback now use zlib level 6;
  explicitly setting `CompressionLevel(5)` retains the previous default level.
* PNG decoding avoids a separate allocation for its CRC32 accumulator.
* PNG Average-filter processing is faster during encode and decode.
* Paletted and uncompressed PNG encoding uses less temporary memory.
* Partial-alpha RGBA64 encoding avoids per-pixel allocations,
  and packed palettes encode faster.
* Minimum Go version raised from 1.24 to 1.25,
  following the klauspost/compress dependency update.

### Fixed

* Encoder rejects dimensions beyond PNG limits before scanning pixels
  or writing output, and checks row-buffer sizes to prevent integer overflow.
* Decoder rejects chunks above PNG's 31-bit length limit
  before reading their payload.
  Encoder rejects oversized chunks and `AdvancedEncoder.BufferSize` values
  beyond the same limit.
* Pooled encoder buffers no longer retain the source image, destination writer,
  or write error after `Encode` returns; zlib finalization errors are returned.

### Removed

* Runtime SSSE3 detection no longer depends on `golang.org/x/sys`.

[1.3.0]: https://github.com/WoozyMasta/png/compare/v1.2.0...v1.3.0

## [1.2.0][] - 2026-07-15

### Changed

* Encoder: five filter-candidate rows and the previous row
  now share a single backing allocation instead of six separate ones
  (24 -> 19 allocs per encode on a 640x480 image, output unchanged).
  Helps single-image and pooled-less batch encoding;
  the `BufferPool` path was already allocation-free.
* Decoder: remaining per-pixel `Set*` paths write directly
  into the image `Pix` buffer
  (low-bit palette decode -51%, 16-bit truecolor -10%; output unchanged).
* `Encoder` is now a true drop-in replacement for `image/png.Encoder`:
  it exposes exactly `CompressionLevel` and `BufferPool`, in the same order,
  so both keyed and unkeyed struct literals compile after switching the import.
  The `BufferSize` option moved to `AdvancedEncoder`, which embeds `Encoder`.
  Migrate `png.Encoder{BufferSize: n}` to `png.AdvancedEncoder{BufferSize: n}`.
* Minimum Go version lowered from 1.25 to 1.24,
  matching actual usage (`klauspost/compress` sets the floor).
  `golang.org/x/sys` downgraded to v0.41.0 to allow it;
  no functional or API change.

### Fixed

* Decoder: `BufferPool` no longer produces corrupted output.
  The first row of each (interlaced) pass now correctly treats
  the previous row as all zeroes instead of reusing dirty pooled bytes,
  which broke the Up, Average and Paeth filters.
* Encoder: `BufferSize` is now honored when an
  `EncoderBuffer` is reused via `BufferPool`.
  Previously the buffered writer kept the size from the first encode,
  so a later `BufferSize` change had no effect
  and IDAT chunks stayed the original size.

[1.2.0]: https://github.com/WoozyMasta/png/compare/v1.1.0...v1.2.0

## [1.1.0][] - 2026-06-15

### Added

* `purego` build tag compile-time
  and `PNG_PUREGO=1` runtime environment variable
  to force the pure-Go paths (no assembly);

### Changed

* Encoder: concrete-type fast paths for 16-bit images
  (`Gray16`/`RGBA64`/`NRGBA64`) remove ~one allocation per pixel
  (307k -> 25 allocs/op on a 640x480 image) and cut encode memory 35-68%.
* Decoder: 16-bit truecolor / grayscale-alpha and non-transparent `Gray16`
  rows are copied directly into the pixel buffer.
* `writeChunk` reuses `crc32.IEEETable` instead of allocating a hash per chunk.
* SIMD (amd64, avo-generated): SSE2 Up-filter add/SAD and SSSE3 `PSHUFB`
  RGB<->RGBA conversion, with a pure-Go fallback elsewhere;
  geomean -30% time vs 1.0.0.

[1.1.0]: https://github.com/WoozyMasta/png/compare/v1.0.0...v1.1.0

## [1.0.0][] - 2026-02-10

### Added

* Encoder: `HuffmanOnly` compression level and numeric zlib levels 1-9.
* Encoder: `BufferPool` and `BufferSize` options.
* Decoder type with optional `BufferPool` for row buffers;
  `Decoder.Decode()` method.

### Changed

* `compress/zlib` replaced with `klauspost/compress/zlib`
  (faster encode/decode, fewer allocs).
* Decoder: Paeth filter fast paths for 1/3/4 bytes per pixel.
* Struct field order tuned with betteralign (reduced padding, smaller structs).
* Style: some conditionals rewritten as switch; empty branches removed (linter)

[1.0.0]: https://github.com/WoozyMasta/png/tree/v1.0.0

<!--links-->
[Keep a Changelog]: https://keepachangelog.com/en/1.1.0/
[Semantic Versioning]: https://semver.org/spec/v2.0.0.html
