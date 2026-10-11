package png

import (
	"bytes"
	"image"
	"image/color"
	"io"
	"os"
	"testing"
)

// opaqueBenchmarkImage can be filled and checked for opaque pixels.
type opaqueBenchmarkImage interface {
	image.Image
	Opaque() bool
	Set(x, y int, c color.Color)
}

// BenchmarkPaeth measures the Paeth predictor's per-pixel cost.
func BenchmarkPaeth(b *testing.B) {
	for i := 0; b.Loop(); i++ {
		paeth(uint8(i>>16), uint8(i>>8), uint8(i))
	}

	reportMPixPerSecond(b, 1)
}

// BenchmarkDecodeGray measures decoding throughput for an 8-bit grayscale image.
func BenchmarkDecodeGray(b *testing.B) {
	benchmarkDecode(b, "testdata/benchGray.png", 1)
}

// BenchmarkDecodeNRGBAGradient measures decoding throughput for an NRGBA gradient.
func BenchmarkDecodeNRGBAGradient(b *testing.B) {
	benchmarkDecode(b, "testdata/benchNRGBA-gradient.png", 4)
}

// BenchmarkDecodeNRGBAOpaque measures decoding throughput for an opaque NRGBA image.
func BenchmarkDecodeNRGBAOpaque(b *testing.B) {
	benchmarkDecode(b, "testdata/benchNRGBA-opaque.png", 4)
}

// BenchmarkDecodePaletted measures decoding throughput for an indexed-color image.
func BenchmarkDecodePaletted(b *testing.B) {
	benchmarkDecode(b, "testdata/benchPaletted.png", 1)
}

// BenchmarkDecodeRGB measures decoding throughput for a true-color image.
func BenchmarkDecodeRGB(b *testing.B) {
	benchmarkDecode(b, "testdata/benchRGB.png", 4)
}

// BenchmarkDecodeInterlacing measures decoding throughput for an Adam7 image.
func BenchmarkDecodeInterlacing(b *testing.B) {
	benchmarkDecode(b, "testdata/benchRGB-interlace.png", 4)
}

// BenchmarkDecodeGray16 measures decoding throughput for a generated Gray16 image.
func BenchmarkDecodeGray16(b *testing.B) {
	const width, height = 640, 480

	img := image.NewGray16(image.Rect(0, 0, width, height))

	for y := range height {
		for x := range width {
			img.SetGray16(x, y, color.Gray16{Y: uint16((x*131 + y*17) & 0xffff)})
		}
	}

	benchmarkDecodeImage(b, img, 2)
}

// BenchmarkDecodeRGBA64 measures decoding throughput for a generated RGBA64 image.
func BenchmarkDecodeRGBA64(b *testing.B) {
	const width, height = 640, 480

	img := image.NewRGBA64(image.Rect(0, 0, width, height))

	for y := range height {
		for x := range width {
			img.SetRGBA64(x, y, color.RGBA64{
				R: uint16(x * 97),
				G: uint16(y * 131),
				B: uint16((x + y) * 71),
				A: 0xffff,
			})
		}
	}

	benchmarkDecodeImage(b, img, 8)
}

// BenchmarkDecodeNRGBA64 measures decoding throughput for a generated NRGBA64 image.
func BenchmarkDecodeNRGBA64(b *testing.B) {
	const width, height = 640, 480

	img := image.NewNRGBA64(image.Rect(0, 0, width, height))

	for y := range height {
		for x := range width {
			img.SetNRGBA64(x, y, color.NRGBA64{
				R: uint16(x * 97),
				G: uint16(y * 131),
				B: uint16((x + y) * 71),
				A: uint16(0x4000 + (x+y)*53),
			})
		}
	}

	if img.Opaque() {
		b.Fatal("expected image not to be opaque")
	}

	benchmarkDecodeImage(b, img, 8)
}

// BenchmarkEncodeGray measures encoding throughput for a 640x480 grayscale image.
func BenchmarkEncodeGray(b *testing.B) {
	img := image.NewGray(image.Rect(0, 0, 640, 480))

	b.SetBytes(640 * 480 * 1)
	b.ReportAllocs()

	for b.Loop() {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}

	reportMPixPerSecond(b, img.Bounds().Dx()*img.Bounds().Dy())
}

// BenchmarkEncodeGrayWithBufferPool measures grayscale encoding with buffer reuse.
func BenchmarkEncodeGrayWithBufferPool(b *testing.B) {
	img := image.NewGray(image.Rect(0, 0, 640, 480))
	e := Encoder{
		BufferPool: &pool{},
	}

	b.SetBytes(640 * 480 * 1)
	b.ReportAllocs()

	for b.Loop() {
		if err := e.Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}

	reportMPixPerSecond(b, img.Bounds().Dx()*img.Bounds().Dy())
}

// BenchmarkEncodeNRGBOpaque measures encoding throughput for opaque NRGBA pixels.
func BenchmarkEncodeNRGBOpaque(b *testing.B) {
	img := image.NewNRGBA(image.Rect(0, 0, 640, 480))
	benchmarkEncodeOpaque(b, img, color.NRGBA{0, 0, 0, 255})
}

// BenchmarkEncodeNRGBA measures encoding throughput for a non-opaque NRGBA image.
func BenchmarkEncodeNRGBA(b *testing.B) {
	img := image.NewNRGBA(image.Rect(0, 0, 640, 480))
	if img.Opaque() {
		b.Fatal("expected image not to be opaque")
	}

	b.SetBytes(640 * 480 * 4)
	b.ReportAllocs()

	for b.Loop() {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}

	reportMPixPerSecond(b, img.Bounds().Dx()*img.Bounds().Dy())
}

// BenchmarkEncodePaletted measures encoding throughput for an indexed-color image.
func BenchmarkEncodePaletted(b *testing.B) {
	img := image.NewPaletted(image.Rect(0, 0, 640, 480), color.Palette{
		color.RGBA{0, 0, 0, 255},
		color.RGBA{255, 255, 255, 255},
	})

	b.SetBytes(640 * 480 * 1)
	b.ReportAllocs()

	for b.Loop() {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}

	reportMPixPerSecond(b, img.Bounds().Dx()*img.Bounds().Dy())
}

// BenchmarkEncodeRGBOpaque measures encoding throughput for opaque RGBA pixels.
func BenchmarkEncodeRGBOpaque(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 640, 480))
	benchmarkEncodeOpaque(b, img, color.RGBA{0, 0, 0, 255})
}

// BenchmarkEncodeRGBA measures encoding throughput for pixels with mixed alpha.
func BenchmarkEncodeRGBA(b *testing.B) {
	const width, height = 640, 480

	img := image.NewRGBA(image.Rect(0, 0, width, height))

	for y := range height {
		for x := range width {
			percent := (x + y) % 100
			switch {
			case percent < 10: // 10% of pixels are translucent (have alpha >0 and <255)
				img.Set(x, y, color.NRGBA{uint8(x), uint8(y), byte((x * y) & 0xff), uint8(percent)})

			case percent < 40: // 30% of pixels are transparent (have alpha == 0)
				img.Set(x, y, color.NRGBA{uint8(x), uint8(y), byte((x * y) & 0xff), 0})

			default: // 60% of pixels are opaque (have alpha == 255)
				img.Set(x, y, color.NRGBA{uint8(x), uint8(y), byte((x * y) & 0xff), 255})
			}
		}
	}

	if img.Opaque() {
		b.Fatal("expected image not to be opaque")
	}

	b.SetBytes(width * height * 4)
	b.ReportAllocs()

	for b.Loop() {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}

	reportMPixPerSecond(b, img.Bounds().Dx()*img.Bounds().Dy())
}

// BenchmarkEncodeGray16 measures encoding throughput for a 640x480 Gray16 image.
func BenchmarkEncodeGray16(b *testing.B) {
	const width, height = 640, 480

	img := image.NewGray16(image.Rect(0, 0, width, height))

	for y := range height {
		for x := range width {
			img.SetGray16(x, y, color.Gray16{Y: uint16((x*131 + y*17) & 0xffff)})
		}
	}

	b.SetBytes(width * height * 2)
	b.ReportAllocs()

	for b.Loop() {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}

	reportMPixPerSecond(b, img.Bounds().Dx()*img.Bounds().Dy())
}

// BenchmarkEncodeRGBA64 measures encoding throughput for an opaque RGBA64 image.
func BenchmarkEncodeRGBA64(b *testing.B) {
	const width, height = 640, 480

	img := image.NewRGBA64(image.Rect(0, 0, width, height))

	for y := range height {
		for x := range width {
			img.SetRGBA64(x, y, color.RGBA64{
				R: uint16(x * 97),
				G: uint16(y * 131),
				B: uint16((x + y) * 71),
				A: 0xffff,
			})
		}
	}

	if !img.Opaque() {
		b.Fatal("expected image to be opaque")
	}

	b.SetBytes(width * height * 8)
	b.ReportAllocs()

	for b.Loop() {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}

	reportMPixPerSecond(b, img.Bounds().Dx()*img.Bounds().Dy())
}

// BenchmarkEncodeNRGBA64 measures encoding throughput for a non-opaque NRGBA64 image.
func BenchmarkEncodeNRGBA64(b *testing.B) {
	const width, height = 640, 480

	img := image.NewNRGBA64(image.Rect(0, 0, width, height))

	for y := range height {
		for x := range width {
			img.SetNRGBA64(x, y, color.NRGBA64{
				R: uint16(x * 97),
				G: uint16(y * 131),
				B: uint16((x + y) * 71),
				A: uint16(0x4000 + (x+y)*53),
			})
		}
	}

	if img.Opaque() {
		b.Fatal("expected image not to be opaque")
	}

	b.SetBytes(width * height * 8)
	b.ReportAllocs()

	for b.Loop() {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}

	reportMPixPerSecond(b, img.Bounds().Dx()*img.Bounds().Dy())
}

// benchmarkDecode measures decoding throughput for a PNG fixture.
func benchmarkDecode(b *testing.B, filename string, bytesPerPixel int) {
	data, err := os.ReadFile(filename)
	if err != nil {
		b.Fatal(err)
	}

	cfg, err := DecodeConfig(bytes.NewReader(data))
	if err != nil {
		b.Fatal(err)
	}

	pixelsPerOp := cfg.Width * cfg.Height
	b.SetBytes(int64(pixelsPerOp * bytesPerPixel))
	b.ReportAllocs()

	for b.Loop() {
		if _, err := Decode(bytes.NewReader(data)); err != nil {
			b.Fatal(err)
		}
	}

	reportMPixPerSecond(b, pixelsPerOp)
}

// benchmarkDecodeImage encodes m once (outside the timed loop)
// and then benchmarks decoding it.
// Used for formats that have no committed testdata file,
// notably the 16-bit color types.
func benchmarkDecodeImage(b *testing.B, m image.Image, bytesPerPixel int) {
	var buf bytes.Buffer

	if err := Encode(&buf, m); err != nil {
		b.Fatal(err)
	}

	data := buf.Bytes()
	bd := m.Bounds()
	pixelsPerOp := bd.Dx() * bd.Dy()
	b.SetBytes(int64(pixelsPerOp * bytesPerPixel))
	b.ReportAllocs()

	for b.Loop() {
		if _, err := Decode(bytes.NewReader(data)); err != nil {
			b.Fatal(err)
		}
	}

	reportMPixPerSecond(b, pixelsPerOp)
}

// benchmarkEncodeOpaque measures encoding for a fully opaque four-byte image.
func benchmarkEncodeOpaque(b *testing.B, img opaqueBenchmarkImage, fillColor color.Color) {
	b.Helper()

	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			img.Set(x, y, fillColor)
		}
	}

	if !img.Opaque() {
		b.Fatal("expected image to be opaque")
	}

	pixelsPerOp := bounds.Dx() * bounds.Dy()
	b.SetBytes(int64(pixelsPerOp * 4))
	b.ReportAllocs()

	for b.Loop() {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}

	reportMPixPerSecond(b, pixelsPerOp)
}

// reportMPixPerSecond reports the benchmark's pixel throughput in megapixels per second.
func reportMPixPerSecond(b *testing.B, pixelsPerOperation int) {
	megapixelsPerSecond := float64(b.N) * float64(pixelsPerOperation) / b.Elapsed().Seconds() / 1e6
	b.ReportMetric(megapixelsPerSecond, "MPix/s")
}
