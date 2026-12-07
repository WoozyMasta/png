package png

import (
	"bytes"
	"image"
	"image/color"
	stdpng "image/png"
	"io"
	"os"
	"testing"
)

// benchmarkImplementation holds the selected public encode and decode paths.
type benchmarkImplementation struct {
	encode       func(io.Writer, image.Image) error
	decode       func(io.Reader) (image.Image, error)
	decodeConfig func(io.Reader) (image.Config, error)
	stdlib       bool
}

// stdlibBufferPool reuses one standard-library EncoderBuffer between encodes.
type stdlibBufferPool struct {
	buffer *stdpng.EncoderBuffer
}

// BenchmarkDecodeGray measures decoding throughput for an 8-bit grayscale image.
func BenchmarkDecodeGray(b *testing.B) {
	benchmarkDecode(b, "testdata/benchGray.png")
}

// BenchmarkDecodeNRGBAGradient measures decoding throughput for an NRGBA gradient.
func BenchmarkDecodeNRGBAGradient(b *testing.B) {
	benchmarkDecode(b, "testdata/benchNRGBA-gradient.png")
}

// BenchmarkDecodeNRGBAOpaque measures decoding throughput for an opaque NRGBA image.
func BenchmarkDecodeNRGBAOpaque(b *testing.B) {
	benchmarkDecode(b, "testdata/benchNRGBA-opaque.png")
}

// BenchmarkDecodePaletted measures decoding throughput for an indexed-color image.
func BenchmarkDecodePaletted(b *testing.B) {
	benchmarkDecode(b, "testdata/benchPaletted.png")
}

// BenchmarkDecodeRGB measures decoding throughput for a true-color image.
func BenchmarkDecodeRGB(b *testing.B) {
	benchmarkDecode(b, "testdata/benchRGB.png")
}

// BenchmarkDecodeInterlacing measures decoding throughput for an Adam7 image.
func BenchmarkDecodeInterlacing(b *testing.B) {
	benchmarkDecode(b, "testdata/benchRGB-interlace.png")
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

	benchmarkDecodeImage(b, img)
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

	benchmarkDecodeImage(b, img)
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

	benchmarkDecodeImage(b, img)
}

// BenchmarkEncodeGray measures encoding throughput for a 640x480 grayscale image.
func BenchmarkEncodeGray(b *testing.B) {
	benchmarkEncodeImage(b, benchmarkGray())
}

// BenchmarkEncodeGrayWithBufferPool measures grayscale encoding with buffer reuse.
func BenchmarkEncodeGrayWithBufferPool(b *testing.B) {
	img := benchmarkGray()
	implementation := benchmarkImplementationFor(b)

	var encode func(io.Writer, image.Image) error

	if implementation.stdlib {
		encoder := &stdpng.Encoder{BufferPool: &stdlibBufferPool{}}
		encode = encoder.Encode
	} else {
		encoder := &Encoder{BufferPool: &pool{}}
		encode = encoder.Encode
	}

	benchmarkEncodeWith(b, img, encode)
}

// BenchmarkEncodeNRGBOpaque measures encoding throughput for opaque NRGBA pixels.
func BenchmarkEncodeNRGBOpaque(b *testing.B) {
	img := image.NewNRGBA(image.Rect(0, 0, 640, 480))
	fillBenchmarkNRGBAOpaque(img)
	benchmarkEncodeImage(b, img)
}

// BenchmarkEncodeNRGBA measures encoding throughput for a non-opaque NRGBA image.
func BenchmarkEncodeNRGBA(b *testing.B) {
	img := image.NewNRGBA(image.Rect(0, 0, 640, 480))
	fillBenchmarkNRGBA(img)
	benchmarkEncodeImage(b, img)
}

// BenchmarkEncodePaletted measures encoding throughput for an indexed-color image.
func BenchmarkEncodePaletted(b *testing.B) {
	img := image.NewPaletted(image.Rect(0, 0, 640, 480), color.Palette{
		color.RGBA{0, 0, 0, 255},
		color.RGBA{255, 255, 255, 255},
	})
	for y := range img.Rect.Dy() {
		for x := range img.Rect.Dx() {
			img.Pix[y*img.Stride+x] = uint8((x/32 + y/16) & 1)
		}
	}

	benchmarkEncodeImage(b, img)
}

// BenchmarkEncodeRGBOpaque measures encoding throughput for opaque RGBA pixels.
func BenchmarkEncodeRGBOpaque(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 640, 480))
	fillBenchmarkRGBAOpaque(img)
	benchmarkEncodeImage(b, img)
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

	benchmarkEncodeImage(b, img)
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

	benchmarkEncodeImage(b, img)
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

	benchmarkEncodeImage(b, img)
}

// BenchmarkEncodeRGBA64Alpha measures encoding of premultiplied RGBA64 pixels with mixed alpha.
func BenchmarkEncodeRGBA64Alpha(b *testing.B) {
	img := benchmarkRGBA64Alpha()
	if img.Opaque() {
		b.Fatal("expected image not to be opaque")
	}

	benchmarkEncodeImage(b, img)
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

	benchmarkEncodeImage(b, img)
}

// Get returns the buffer retained from the last standard-library encode.
func (p *stdlibBufferPool) Get() *stdpng.EncoderBuffer {
	return p.buffer
}

// Put retains a standard-library buffer for the next encode.
func (p *stdlibBufferPool) Put(buffer *stdpng.EncoderBuffer) {
	p.buffer = buffer
}

// benchmarkImplementationFor selects the implementation named by PNG_BENCH_IMPL.
func benchmarkImplementationFor(b *testing.B) benchmarkImplementation {
	b.Helper()

	switch implementation := os.Getenv("PNG_BENCH_IMPL"); implementation {
	case "", "optimized":
		return benchmarkImplementation{
			encode:       Encode,
			decode:       Decode,
			decodeConfig: DecodeConfig,
		}

	case "stdlib":
		return benchmarkImplementation{
			encode:       stdpng.Encode,
			decode:       stdpng.Decode,
			decodeConfig: stdpng.DecodeConfig,
			stdlib:       true,
		}

	default:
		b.Fatalf("invalid PNG_BENCH_IMPL %q: want stdlib or optimized", implementation)

		return benchmarkImplementation{}
	}
}

// benchmarkDecode measures fixture decoding throughput with the selected implementation.
func benchmarkDecode(b *testing.B, filename string) {
	implementation := benchmarkImplementationFor(b)

	data, err := os.ReadFile(filename)
	if err != nil {
		b.Fatal(err)
	}

	cfg, err := implementation.decodeConfig(bytes.NewReader(data))
	if err != nil {
		b.Fatal(err)
	}

	pixelsPerOperation := cfg.Width * cfg.Height

	b.ReportAllocs()

	for b.Loop() {
		if _, err := implementation.decode(bytes.NewReader(data)); err != nil {
			b.Fatal(err)
		}
	}

	reportMPixPerSecond(b, pixelsPerOperation)
}

// benchmarkDecodeImage uses a standard-library encoded fixture for both implementations.
func benchmarkDecodeImage(b *testing.B, img image.Image) {
	var encoded bytes.Buffer

	if err := stdpng.Encode(&encoded, img); err != nil {
		b.Fatal(err)
	}

	implementation := benchmarkImplementationFor(b)
	pixelsPerOperation := img.Bounds().Dx() * img.Bounds().Dy()

	b.ReportAllocs()

	for b.Loop() {
		if _, err := implementation.decode(bytes.NewReader(encoded.Bytes())); err != nil {
			b.Fatal(err)
		}
	}

	reportMPixPerSecond(b, pixelsPerOperation)
}

// benchmarkEncodeImage encodes an image through the selected public implementation.
func benchmarkEncodeImage(b *testing.B, img image.Image) {
	implementation := benchmarkImplementationFor(b)
	benchmarkEncodeWith(b, img, implementation.encode)
}

// benchmarkEncodeWith reports the full PNG size and times repeated public encodes.
func benchmarkEncodeWith(
	b *testing.B,
	img image.Image,
	encode func(io.Writer, image.Image) error,
) {
	var output bytes.Buffer

	if err := encode(&output, img); err != nil {
		b.Fatal(err)
	}

	pngSize := output.Len()
	pixelsPerOperation := img.Bounds().Dx() * img.Bounds().Dy()

	b.ReportAllocs()

	for b.Loop() {
		if err := encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}

	b.ReportMetric(float64(pngSize), "PNG-B/op")
	reportMPixPerSecond(b, pixelsPerOperation)
}

// benchmarkGray returns the shared deterministic input for the Gray encode flows.
func benchmarkGray() *image.Gray {
	const width, height = 640, 480

	img := image.NewGray(image.Rect(0, 0, width, height))

	for y := range height {
		for x := range width {
			img.Pix[y*img.Stride+x] = uint8((x*13 + y*7 + (x/16+y/8)*23) & 0xff)
		}
	}

	return img
}

// benchmarkRGBA64Alpha returns a deterministic premultiplied RGBA64 image with mixed alpha.
func benchmarkRGBA64Alpha() *image.RGBA64 {
	const width, height = 640, 480

	img := image.NewRGBA64(image.Rect(0, 0, width, height))

	for y := range height {
		for x := range width {
			var alpha uint16

			switch (x/16 + y/8) % 4 {
			case 0:
				alpha = 0

			case 1:
				alpha = 0xffff

			default:
				alpha = uint16((0x1000 + (x*97+y*53)%0xefff) & 0xffff)
			}

			r := uint16((x*97 + y*17) & 0xffff)
			g := uint16((x*31 + y*131) & 0xffff)
			b := uint16((x*71 + y*43) & 0xffff)

			img.SetRGBA64(x, y, color.RGBA64{
				R: uint16((uint32(r) * uint32(alpha) / 0xffff) & 0xffff),
				G: uint16((uint32(g) * uint32(alpha) / 0xffff) & 0xffff),
				B: uint16((uint32(b) * uint32(alpha) / 0xffff) & 0xffff),
				A: alpha,
			})
		}
	}

	return img
}

// fillBenchmarkNRGBA creates varied RGB values and mixed alpha, including transparent pixels.
func fillBenchmarkNRGBA(img *image.NRGBA) {
	const (
		width  = 640
		alpha0 = 0
		alpha1 = 64
		alpha2 = 160
		alpha3 = 255
	)

	alpha := [4]uint8{alpha0, alpha1, alpha2, alpha3}

	for y := range img.Rect.Dy() {
		for x := range width {
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(x*3 + y*5),
				G: uint8(x*7 + y*11),
				B: uint8((x*13 + y*17) & 0xff),
				A: alpha[(x/16+y/8)%len(alpha)],
			})
		}
	}
}

// fillBenchmarkOpaque varies RGB while keeping every pixel fully opaque.
func fillBenchmarkOpaque(pix []byte, stride, width, height int) {
	for y := range height {
		for x := range width {
			offset := y*stride + x*4
			pix[offset+0] = uint8(x*3 + y*5)
			pix[offset+1] = uint8(x*7 + y*11)
			pix[offset+2] = uint8((x*13 + y*17) & 0xff)
			pix[offset+3] = 0xff
		}
	}
}

// fillBenchmarkNRGBAOpaque prepares a varied opaque NRGBA benchmark image.
func fillBenchmarkNRGBAOpaque(img *image.NRGBA) {
	fillBenchmarkOpaque(img.Pix, img.Stride, img.Rect.Dx(), img.Rect.Dy())
}

// fillBenchmarkRGBAOpaque prepares the same varied opaque pixels in an RGBA image.
func fillBenchmarkRGBAOpaque(img *image.RGBA) {
	fillBenchmarkOpaque(img.Pix, img.Stride, img.Rect.Dx(), img.Rect.Dy())
}

// reportMPixPerSecond reports pixels processed per second in megapixels.
func reportMPixPerSecond(b *testing.B, pixelsPerOperation int) {
	megapixelsPerSecond := float64(b.N) * float64(pixelsPerOperation) / b.Elapsed().Seconds() / 1e6
	b.ReportMetric(megapixelsPerSecond, "MPix/s")
}
