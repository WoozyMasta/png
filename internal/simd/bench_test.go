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
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		AddInto(dst, src)
	}
}

// BenchmarkSubAndSumAbs measures difference and absolute-sum throughput.
func BenchmarkSubAndSumAbs(b *testing.B) {
	a := makeRow(1)
	c := makeRow(2)
	dst := make([]byte, rowLen)
	b.SetBytes(rowLen)
	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		_ = SubAndSumAbs(dst, a, c)
	}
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
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		ExpandRGBToRGBA(dst, src, px)
	}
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
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		CompactRGBAToRGB(dst, src, px)
	}
}

// makeRow returns deterministic RGBA row data for SIMD benchmarks.
func makeRow(seed byte) []byte {
	b := make([]byte, rowLen)
	for i := range b {
		b[i] = byte(i)*31 + seed
	}

	return b
}
