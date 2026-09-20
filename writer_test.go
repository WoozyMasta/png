// Copyright 2009 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package png

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"io"
	"testing"
)

// pool retains an encoder buffer for reuse in writer tests and benchmarks.
type pool struct {
	b *EncoderBuffer
}

// TestWriter checks PNG Suite images after an encode-and-decode round trip.
func TestWriter(t *testing.T) {
	// The filenames variable is declared in reader_test.go.
	names := filenames
	if testing.Short() {
		names = filenamesShort
	}

	for _, fn := range names {
		qfn := "testdata/pngsuite/" + fn + ".png"
		// Read the image.
		m0, err := readPNG(qfn)
		if err != nil {
			t.Error(fn, err)

			continue
		}

		// Read the image again, encode it, and decode it.
		m1, err := readPNG(qfn)
		if err != nil {
			t.Error(fn, err)

			continue
		}

		m2, err := encodeDecode(m1)
		if err != nil {
			t.Error(fn, err)

			continue
		}

		// Compare the two.
		err = diff(m0, m2)
		if err != nil {
			t.Error(fn, err)

			continue
		}
	}
}

// TestWriterPaletted checks encoded bit depths and unpacked row lengths for palettes.
func TestWriterPaletted(t *testing.T) {
	const width, height = 32, 16

	testCases := []struct {
		plen     int
		bitdepth uint8
		datalen  int
	}{

		{
			plen:     256,
			bitdepth: 8,
			datalen:  (1 + width) * height,
		},

		{
			plen:     128,
			bitdepth: 8,
			datalen:  (1 + width) * height,
		},

		{
			plen:     16,
			bitdepth: 4,
			datalen:  (1 + width/2) * height,
		},

		{
			plen:     4,
			bitdepth: 2,
			datalen:  (1 + width/4) * height,
		},

		{
			plen:     2,
			bitdepth: 1,
			datalen:  (1 + width/8) * height,
		},
	}

	for _, tc := range testCases {
		t.Run(fmt.Sprintf("plen-%d", tc.plen), func(t *testing.T) {
			// Create a paletted image with the correct palette length
			palette := make(color.Palette, tc.plen)
			for i := range palette {
				palette[i] = color.NRGBA{
					R: uint8(i),
					G: uint8(i),
					B: uint8(i),
					A: 255,
				}
			}

			m0 := image.NewPaletted(image.Rect(0, 0, width, height), palette)

			i := 0

			for y := range height {
				for x := range width {
					m0.SetColorIndex(x, y, byte((i%tc.plen)&0xff))

					i++
				}
			}

			// Encode the image
			var b bytes.Buffer

			if err := Encode(&b, m0); err != nil {
				t.Error(err)

				return
			}

			const chunkFieldsLength = 12 // 4 bytes for length, name and crc

			data := b.Bytes()
			i = len(pngHeader)

			for i < len(data)-chunkFieldsLength {
				length := binary.BigEndian.Uint32(data[i : i+4])
				name := string(data[i+4 : i+8])

				switch name {
				case "IHDR":
					bitdepth := data[i+8+8]
					if bitdepth != tc.bitdepth {
						t.Errorf("got bitdepth %d, want %d", bitdepth, tc.bitdepth)
					}

				case "IDAT":
					// Uncompress the image data
					r, err := zlib.NewReader(bytes.NewReader(data[i+8 : i+8+int(length)]))
					if err != nil {
						t.Error(err)

						return
					}

					n, err := io.Copy(io.Discard, io.LimitReader(r, int64(tc.datalen)+1))
					if err != nil {
						t.Errorf("got error while reading image data: %v", err)
					}

					if n != int64(tc.datalen) {
						t.Errorf("got uncompressed data length %d, want %d", n, tc.datalen)
					}
				}

				i += chunkFieldsLength + int(length)
			}
		})
	}
}

// TestWriterLevels checks compression levels and decodability of their output.
func TestWriterLevels(t *testing.T) {
	m := image.NewNRGBA(image.Rect(0, 0, 100, 100))

	var b1, b2 bytes.Buffer

	if err := (&Encoder{}).Encode(&b1, m); err != nil {
		t.Fatal(err)
	}

	noenc := &Encoder{CompressionLevel: NoCompression}
	if err := noenc.Encode(&b2, m); err != nil {
		t.Fatal(err)
	}

	if b2.Len() <= b1.Len() {
		t.Error("DefaultCompression encoding was larger than NoCompression encoding")
	}

	if _, err := Decode(&b1); err != nil {
		t.Error("cannot decode DefaultCompression")
	}

	if _, err := Decode(&b2); err != nil {
		t.Error("cannot decode NoCompression")
	}
}

// TestSubImage checks encoding an image view with non-zero bounds.
func TestSubImage(t *testing.T) {
	m0 := image.NewRGBA(image.Rect(0, 0, 256, 256))

	for y := range 256 {
		for x := range 256 {
			m0.Set(x, y, color.RGBA{uint8(x), uint8(y), 0, 255})
		}
	}

	m0 = m0.SubImage(image.Rect(50, 30, 250, 130)).(*image.RGBA)

	m1, err := encodeDecode(m0)
	if err != nil {
		t.Error(err)

		return
	}

	err = diff(m0, m1)
	if err != nil {
		t.Error(err)

		return
	}
}

// TestWriteRGBA checks round trips for transparent, opaque, and mixed-alpha images.
func TestWriteRGBA(t *testing.T) {
	const width, height = 640, 480

	transparentImg := image.NewRGBA(image.Rect(0, 0, width, height))
	opaqueImg := image.NewRGBA(image.Rect(0, 0, width, height))
	mixedImg := image.NewRGBA(image.Rect(0, 0, width, height))
	translucentImg := image.NewRGBA(image.Rect(0, 0, width, height))

	for y := range height {
		for x := range width {
			opaqueColor := color.RGBA{uint8(x), uint8(y), uint8(y + x), 255}
			translucentColor := color.RGBA{uint8(x) % 128, uint8(y) % 128, uint8(y+x) % 128, 128}
			opaqueImg.Set(x, y, opaqueColor)
			translucentImg.Set(x, y, translucentColor)

			if y%2 == 0 {
				mixedImg.Set(x, y, opaqueColor)
			}
		}
	}

	testCases := []struct {
		name string
		img  image.Image
	}{
		{"Transparent RGBA", transparentImg},
		{"Opaque RGBA", opaqueImg},
		{"50/50 Transparent/Opaque RGBA", mixedImg},
		{"RGBA with variable alpha", translucentImg},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			m0 := tc.img

			m1, err := encodeDecode(m0)
			if err != nil {
				t.Fatal(err)
			}

			err = diff(convertToNRGBA(m0), m1)
			if err != nil {
				t.Error(err)
			}
		})
	}
}

// TestRoundTrip16Bit exercises the 16-bit color paths
// (Gray16, RGBA64 opaque -> cbTC16, NRGBA64 with alpha -> cbTCA16)
// on generated images with odd dimensions, so row lengths are not a multiple of any vector width.
// It locks the encode/decode byte invariants that the 16-bit fast paths rely on.
func TestRoundTrip16Bit(t *testing.T) {
	const w, h = 17, 13

	gray16 := image.NewGray16(image.Rect(0, 0, w, h))
	rgba64 := image.NewRGBA64(image.Rect(0, 0, w, h))
	nrgba64 := image.NewNRGBA64(image.Rect(0, 0, w, h))

	for y := range h {
		for x := range w {
			gray16.SetGray16(x, y, color.Gray16{Y: uint16((x*4099 + y*65521) & 0xffff)})
			rgba64.SetRGBA64(x, y, color.RGBA64{
				R: uint16(x * 3851), G: uint16(y * 4099), B: uint16((x + y) * 257), A: 0xffff,
			})
			nrgba64.SetNRGBA64(x, y, color.NRGBA64{
				R: uint16(x * 3851), G: uint16(y * 4099), B: uint16((x + y) * 257),
				A: uint16(0x1000 + (x+y)*1024),
			})
		}
	}

	for _, tc := range []struct {
		name string
		img  image.Image
	}{
		{"Gray16", gray16},
		{"RGBA64", rgba64},
		{"NRGBA64", nrgba64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m1, err := encodeDecode(tc.img)
			if err != nil {
				t.Fatal(err)
			}

			if err := diff(tc.img, m1); err != nil {
				t.Error(err)
			}
		})
	}
}

// BenchmarkEncodeGray measures encoding throughput for a 640x480 grayscale image.
func BenchmarkEncodeGray(b *testing.B) {
	img := image.NewGray(image.Rect(0, 0, 640, 480))

	b.SetBytes(640 * 480 * 1)
	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}
}

// Get returns the encoder buffer retained from the previous encode.
func (p *pool) Get() *EncoderBuffer {
	return p.b
}

// Put retains b for reuse by the next encode.
func (p *pool) Put(b *EncoderBuffer) {
	p.b = b
}

// TestEncoderIsDropIn locks the drop-in guarantee:
// Encoder must have exactly the same fields, types and order as image/png.Encoder,
// so that even an unkeyed struct literal stays source-compatible after switching the import.
// Adding a field to Encoder (instead of AdvancedEncoder) breaks this on purpose.
func TestEncoderIsDropIn(t *testing.T) {
	// Mirrors the standard library's png.Encoder{png.BestSpeed, nil}.
	enc := Encoder{BestSpeed, nil}
	if enc.CompressionLevel != BestSpeed {
		t.Fatalf("CompressionLevel = %v, want %v", enc.CompressionLevel, BestSpeed)
	}
}

// TestEncoderBufferSizeWithPool verifies that BufferSize
// is honored when an EncoderBuffer is reused via a BufferPool.
// Otherwise the buffered writer keeps the size from the first encode
// and later BufferSize changes have no effect.
func TestEncoderBufferSizeWithPool(t *testing.T) {
	// An image whose compressed IDAT stream is comfortably larger
	// than the small buffer size, so several flushes occur.
	m := image.NewNRGBA(image.Rect(0, 0, 100, 100))

	for y := range 100 {
		for x := range 100 {
			m.Set(x, y, color.NRGBA{uint8(x * 3), uint8(y * 5), byte((x ^ y) & 0xff), 0xff})
		}
	}

	const (
		smallSize = 16
		largeSize = 1 << 15
	)

	var p pool

	// First encode pins the small buffer size into the pooled EncoderBuffer.
	if err := (&AdvancedEncoder{Encoder: Encoder{BufferPool: &p}, BufferSize: smallSize}).Encode(
		io.Discard,
		m,
	); err != nil {
		t.Fatalf("first encode: %v", err)
	}

	// Second encode reuses the same buffer but asks for the large size.
	var pooled bytes.Buffer

	if err := (&AdvancedEncoder{Encoder: Encoder{BufferPool: &p}, BufferSize: largeSize}).Encode(
		&pooled,
		m,
	); err != nil {
		t.Fatalf("pooled encode: %v", err)
	}

	// Reference: same image and BufferSize, but no reuse.
	var ref bytes.Buffer

	if err := (&AdvancedEncoder{BufferSize: largeSize}).Encode(&ref, m); err != nil {
		t.Fatalf("reference encode: %v", err)
	}

	if !bytes.Equal(pooled.Bytes(), ref.Bytes()) {
		t.Errorf("pooled encode differs from reference: max IDAT len pooled=%d ref=%d",
			maxIDATLen(pooled.Bytes()), maxIDATLen(ref.Bytes()))
	}

	if got := maxIDATLen(pooled.Bytes()); got <= smallSize {
		t.Errorf("largest IDAT chunk = %d, want > %d (BufferSize was not applied)", got, smallSize)
	}
}

// BenchmarkEncodeGrayWithBufferPool measures grayscale encoding with buffer reuse.
func BenchmarkEncodeGrayWithBufferPool(b *testing.B) {
	img := image.NewGray(image.Rect(0, 0, 640, 480))
	e := Encoder{
		BufferPool: &pool{},
	}

	b.SetBytes(640 * 480 * 1)
	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		if err := e.Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkEncodeNRGBOpaque measures encoding throughput for opaque NRGBA pixels.
func BenchmarkEncodeNRGBOpaque(b *testing.B) {
	img := image.NewNRGBA(image.Rect(0, 0, 640, 480))
	// Set all pixels to 0xFF alpha to force opaque mode.
	bo := img.Bounds()
	for y := bo.Min.Y; y < bo.Max.Y; y++ {
		for x := bo.Min.X; x < bo.Max.X; x++ {
			img.Set(x, y, color.NRGBA{0, 0, 0, 255})
		}
	}

	if !img.Opaque() {
		b.Fatal("expected image to be opaque")
	}

	b.SetBytes(640 * 480 * 4)
	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkEncodeNRGBA measures encoding throughput for a non-opaque NRGBA image.
func BenchmarkEncodeNRGBA(b *testing.B) {
	img := image.NewNRGBA(image.Rect(0, 0, 640, 480))
	if img.Opaque() {
		b.Fatal("expected image not to be opaque")
	}

	b.SetBytes(640 * 480 * 4)
	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkEncodePaletted measures encoding throughput for an indexed-color image.
func BenchmarkEncodePaletted(b *testing.B) {
	img := image.NewPaletted(image.Rect(0, 0, 640, 480), color.Palette{
		color.RGBA{0, 0, 0, 255},
		color.RGBA{255, 255, 255, 255},
	})

	b.SetBytes(640 * 480 * 1)
	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkEncodeRGBOpaque measures encoding throughput for opaque RGBA pixels.
func BenchmarkEncodeRGBOpaque(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 640, 480))
	// Set all pixels to 0xFF alpha to force opaque mode.
	bo := img.Bounds()
	for y := bo.Min.Y; y < bo.Max.Y; y++ {
		for x := bo.Min.X; x < bo.Max.X; x++ {
			img.Set(x, y, color.RGBA{0, 0, 0, 255})
		}
	}

	if !img.Opaque() {
		b.Fatal("expected image to be opaque")
	}

	b.SetBytes(640 * 480 * 4)
	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}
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
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}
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
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}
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
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}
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
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		if err := Encode(io.Discard, img); err != nil {
			b.Fatal(err)
		}
	}
}

// diff reports whether two images differ in dimensions or pixel colors.
func diff(m0, m1 image.Image) error {
	b0, b1 := m0.Bounds(), m1.Bounds()
	if !b0.Size().Eq(b1.Size()) {
		return fmt.Errorf("dimensions differ: %v vs %v", b0, b1)
	}

	dx := b1.Min.X - b0.Min.X
	dy := b1.Min.Y - b0.Min.Y

	for y := b0.Min.Y; y < b0.Max.Y; y++ {
		for x := b0.Min.X; x < b0.Max.X; x++ {
			c0 := m0.At(x, y)
			c1 := m1.At(x+dx, y+dy)
			r0, g0, b0, a0 := c0.RGBA()
			r1, g1, b1, a1 := c1.RGBA()

			if r0 != r1 || g0 != g1 || b0 != b1 || a0 != a1 {
				return fmt.Errorf("colors differ at (%d, %d): %T%v vs %T%v", x, y, c0, c0, c1, c1)
			}
		}
	}

	return nil
}

// encodeDecode returns m after encoding it to PNG and decoding it again.
func encodeDecode(m image.Image) (image.Image, error) {
	var b bytes.Buffer

	err := Encode(&b, m)
	if err != nil {
		return nil, err
	}

	return Decode(&b)
}

// convertToNRGBA renders m into a canonical NRGBA image.
func convertToNRGBA(m image.Image) *image.NRGBA {
	b := m.Bounds()
	ret := image.NewNRGBA(b)
	draw.Draw(ret, b, m, b.Min, draw.Src)

	return ret
}

// toNRGBA64 renders m into a canonical *image.NRGBA64,
// so two images can be compared exactly - including RGB behind a zero alpha
// and across differing concrete types - by their Pix slices.
func toNRGBA64(m image.Image) *image.NRGBA64 {
	b := m.Bounds()
	ret := image.NewNRGBA64(b)
	draw.Draw(ret, b, m, b.Min, draw.Src)

	return ret
}

// maxIDATLen returns the largest IDAT chunk length in a PNG byte stream.
func maxIDATLen(data []byte) uint32 {
	const chunkFieldsLength = 12 // length + name + crc

	var maxLength uint32

	for i := len(pngHeader); i < len(data)-chunkFieldsLength; {
		length := binary.BigEndian.Uint32(data[i : i+4])
		if string(data[i+4:i+8]) == "IDAT" && length > maxLength {
			maxLength = length
		}

		i += chunkFieldsLength + int(length)
	}

	return maxLength
}
