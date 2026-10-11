package simd

import "testing"

// rowLen is the data length of one 640px RGBA scanline
// (without the filter-type byte):
// the size filter() and the decode ftUp path operate on per row.
const rowLen = 640 * 4

// makeRow returns deterministic RGBA row data for SIMD benchmarks.
// BenchmarkAddInto measures addition throughput for a 640-pixel RGBA row.
func BenchmarkAddInto(b *testing.B) {
	dst := makeRow(1)
	src := makeRow(2)

	b.SetBytes(rowLen)
	b.ReportAllocs()

	for b.Loop() {
		AddInto(dst, src)
	}

	reportMPixPerSecond(b)
}

// BenchmarkSubAndSumAbs measures difference and absolute-sum throughput.
func BenchmarkSubAndSumAbs(b *testing.B) {
	a := makeRow(1)
	c := makeRow(2)
	dst := make([]byte, rowLen)
	b.SetBytes(rowLen)
	b.ReportAllocs()

	for b.Loop() {
		_ = SubAndSumAbs(dst, a, c)
	}

	reportMPixPerSecond(b)
}

// BenchmarkExpandRGBToRGBA measures RGB-to-RGBA conversion throughput.
func BenchmarkExpandRGBToRGBA(b *testing.B) {
	const px = 640

	src := make([]byte, px*3)

	for i := range src {
		src[i] = byte(i)
	}

	dst := make([]byte, px*4)
	b.SetBytes(px * 4)
	b.ReportAllocs()

	for b.Loop() {
		ExpandRGBToRGBA(dst, src, px)
	}

	reportMPixPerSecond(b)
}

// BenchmarkCompactRGBAToRGB measures RGBA-to-RGB conversion throughput.
func BenchmarkCompactRGBAToRGB(b *testing.B) {
	const px = 640

	src := make([]byte, px*4)

	for i := range src {
		src[i] = byte(i)
	}

	dst := make([]byte, px*3)
	b.SetBytes(px * 3)
	b.ReportAllocs()

	for b.Loop() {
		CompactRGBAToRGB(dst, src, px)
	}

	reportMPixPerSecond(b)
}

// makeRow returns deterministic RGBA row data for SIMD benchmarks.
func makeRow(seed byte) []byte {
	b := make([]byte, rowLen)
	for i := range b {
		b[i] = byte(i)*31 + seed
	}

	return b
}

// reportMPixPerSecond reports pixel throughput in megapixels per second.
func reportMPixPerSecond(b *testing.B) {
	const pixelsPerOperation = rowLen / 4

	megapixelsPerSecond := float64(b.N) * float64(pixelsPerOperation) / b.Elapsed().Seconds() / 1e6
	b.ReportMetric(megapixelsPerSecond, "MPix/s")
}
