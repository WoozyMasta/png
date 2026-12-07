// Copyright 2009 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package png

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"io"
	"strconv"
	"testing"
)

// pool retains an encoder buffer for reuse in writer tests and benchmarks.
type pool struct {
	b *EncoderBuffer
}

// failingWriter returns an error after accepting limit bytes.
type failingWriter struct {
	limit   int   // maximum bytes accepted before failure
	written int   // bytes accepted so far
	err     error // returned after the limit
}

// dimensionTestImage exposes oversized bounds without allocating pixel data.
type dimensionTestImage struct {
	bounds  image.Rectangle
	atCalls int
}

// dimensionTestPool records buffer requests made during validation.
type dimensionTestPool struct {
	getCalls int
}

// Write accepts data up to the configured limit, then returns the configured error.
func (w *failingWriter) Write(p []byte) (int, error) {
	if w.written >= w.limit {
		return 0, w.err
	}

	n := min(len(p), w.limit-w.written)
	w.written += n

	if n != len(p) {
		return n, w.err
	}

	return n, nil
}

// At counts pixel reads to verify dimension checks run before image scans.
func (m *dimensionTestImage) At(int, int) color.Color {
	m.atCalls++

	return color.Gray{}
}

// Bounds returns the dimensions under test.
func (m *dimensionTestImage) Bounds() image.Rectangle {
	return m.bounds
}

// ColorModel selects the grayscale encoder path without an opacity scan.
func (*dimensionTestImage) ColorModel() color.Model {
	return color.GrayModel
}

// Get counts calls and provides no reusable buffer.
func (p *dimensionTestPool) Get() *EncoderBuffer {
	p.getCalls++

	return nil
}

// Put discards any buffer returned by an encoder test.
func (*dimensionTestPool) Put(*EncoderBuffer) {}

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

			generic := struct{ image.PalettedImage }{PalettedImage: m0}

			var fallback bytes.Buffer

			if err := Encode(&fallback, generic); err != nil {
				t.Fatal(err)
			}

			if !bytes.Equal(b.Bytes(), fallback.Bytes()) {
				t.Fatal("paletted fast path differs from generic conversion")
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
	for _, tc := range []struct {
		name  string
		level CompressionLevel
		want  int
	}{
		{name: "default", level: DefaultCompression, want: defaultCompressionLevel},
		{name: "previous default", level: CompressionLevel(5), want: 5},
		{name: "invalid high", level: CompressionLevel(10), want: defaultCompressionLevel},
		{name: "invalid low", level: CompressionLevel(-5), want: defaultCompressionLevel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := levelToZlib(tc.level); got != tc.want {
				t.Errorf("levelToZlib(%d) = %d, want %d", tc.level, got, tc.want)
			}
		})
	}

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

// TestEncodeDimensionOverflow rejects dimensions that exceed PNG limits before scanning pixels.
func TestEncodeDimensionOverflow(t *testing.T) {
	if strconv.IntSize != 64 {
		t.Skip("the oversized PNG dimension requires 64-bit int")
	}

	width := int64(1) << 31
	img := &dimensionTestImage{bounds: image.Rect(0, 0, int(width), 1)}
	pool := &dimensionTestPool{}

	var output bytes.Buffer

	err := (&Encoder{BufferPool: pool}).Encode(&output, img)

	var unsupported UnsupportedError

	if !errors.As(err, &unsupported) {
		t.Fatalf("Encode error = %v, want UnsupportedError", err)
	}

	if img.atCalls != 0 {
		t.Errorf("At called %d times, want no pixel reads", img.atCalls)
	}

	if pool.getCalls != 0 {
		t.Errorf("BufferPool.Get called %d times, want no buffer request", pool.getCalls)
	}

	if output.Len() != 0 {
		t.Errorf("wrote %d bytes before rejecting the image, want 0", output.Len())
	}
}

// TestRowBufferSizeBoundary verifies row and scratch buffer size limits.
func TestRowBufferSizeBoundary(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	width := maxInt / 128

	rowSize, totalSize, err := rowBufferSize(width, 8)
	if err != nil {
		t.Fatalf("rowBufferSize(%d, 8): %v", width, err)
	}

	if rowSize != width+1 {
		t.Errorf("row size = %d, want %d", rowSize, width+1)
	}

	if want := rowSize * (nFilter + 1); totalSize != want {
		t.Errorf("scratch size = %d, want %d", totalSize, want)
	}

	_, _, err = rowBufferSize(width+1, 8)

	var unsupported UnsupportedError

	if !errors.As(err, &unsupported) {
		t.Fatalf("rowBufferSize(%d, 8) error = %v, want UnsupportedError", width+1, err)
	}
}

// TestPNGChunkLengthBoundary verifies PNG's 31-bit chunk length limit.
func TestPNGChunkLengthBoundary(t *testing.T) {
	limit := int(maxChunkLength)
	if got, ok := pngChunkLength(limit); !ok || got != maxChunkLength {
		t.Fatalf("pngChunkLength(%d) = %d, %t; want %d, true", limit, got, ok, maxChunkLength)
	}

	if strconv.IntSize == 64 {
		if _, ok := pngChunkLength(limit + 1); ok {
			t.Errorf("pngChunkLength(%d) accepted a length above the PNG limit", limit+1)
		}
	}
}

// TestAdvancedEncoderBufferSizeLimit rejects IDAT buffer sizes above PNG's chunk limit.
func TestAdvancedEncoderBufferSizeLimit(t *testing.T) {
	if strconv.IntSize != 64 {
		t.Skip("a BufferSize above the PNG chunk limit requires 64-bit int")
	}

	bufferSize := int64(maxChunkLength) + 1
	img := image.NewGray(image.Rect(0, 0, 1, 1))

	var output bytes.Buffer

	err := (&AdvancedEncoder{BufferSize: int(bufferSize)}).Encode(&output, img)

	var unsupported UnsupportedError

	if !errors.As(err, &unsupported) {
		t.Fatalf("Encode error = %v, want UnsupportedError", err)
	}

	if output.Len() != 0 {
		t.Errorf("wrote %d bytes before rejecting BufferSize", output.Len())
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
// (Gray16, RGBA64 opaque and partial alpha, NRGBA64 with alpha)
// on generated images with odd dimensions, so row lengths are not a multiple of any vector width.
// It locks round-trip invariants and compares partial-alpha RGBA64 encoding to the generic path.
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

	t.Run("RGBA64 partial alpha", func(t *testing.T) {
		parentBounds := image.Rect(2, 3, 6, 5)
		parent := image.NewRGBA64(parentBounds)
		pixels := [...]color.RGBA64{
			{R: 0x1000, G: 0x2000, B: 0x3000, A: 0xffff},
			{R: 0x1234, G: 0x5678, B: 0x9abc},
			{R: 0x1234, G: 0x5678, B: 0x9abc, A: 0xffff},
			{R: 0x1000, G: 0x3000, B: 0x7fff, A: 0x7fff},
			{R: 0x1000, G: 0x2000, B: 0x3000, A: 0xffff},
			{R: 0x100, G: 0x180, B: 0x200, A: 0x200},
			{A: 0},
			{R: 0x1fff, G: 0x4000, B: 0x7fff, A: 0x7fff},
		}

		for i, pixel := range pixels {
			x := parentBounds.Min.X + i%parentBounds.Dx()
			y := parentBounds.Min.Y + i/parentBounds.Dx()
			parent.SetRGBA64(x, y, pixel)
		}

		subBounds := image.Rect(3, 3, 6, 5)
		img := parent.SubImage(subBounds).(*image.RGBA64)

		generic := struct{ image.Image }{Image: img}

		for _, level := range [...]CompressionLevel{
			NoCompression,
			BestSpeed,
			DefaultCompression,
			HuffmanOnly,
			BestCompression,
		} {
			var direct, fallback bytes.Buffer

			if err := (&Encoder{CompressionLevel: level}).Encode(&direct, img); err != nil {
				t.Fatalf("direct encode at level %d: %v", level, err)
			}

			if err := (&Encoder{CompressionLevel: level}).Encode(&fallback, generic); err != nil {
				t.Fatalf("generic encode at level %d: %v", level, err)
			}

			if !bytes.Equal(direct.Bytes(), fallback.Bytes()) {
				t.Errorf("RGBA64 fast path differs from generic conversion at level %d", level)
			}
		}
	})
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

	checkReleased := func() {
		t.Helper()

		buffer := (*encoder)(p.b)
		if buffer.m != nil || buffer.w != nil || buffer.err != nil {
			t.Error("pooled encoder retained per-call references")
		}
	}
	checkReleased()

	writeErr := errors.New("test write failure")
	failed := &failingWriter{
		limit: len(pngHeader) + 25,
		err:   writeErr,
	}

	if err := (&AdvancedEncoder{
		Encoder:    Encoder{BufferPool: &p},
		BufferSize: smallSize,
	}).Encode(failed, m); !errors.Is(err, writeErr) {
		t.Fatalf("failed encode error = %v, want %v", err, writeErr)
	}

	checkReleased()

	var recovered bytes.Buffer

	if err := (&AdvancedEncoder{
		Encoder:    Encoder{BufferPool: &p},
		BufferSize: largeSize,
	}).Encode(&recovered, m); err != nil {
		t.Fatalf("encode after writer error: %v", err)
	}

	if !bytes.Equal(recovered.Bytes(), ref.Bytes()) {
		t.Error("pooled encode after writer error differs from reference")
	}

	checkReleased()

	var bestSpeed, bestSpeedRef bytes.Buffer

	if err := (&AdvancedEncoder{
		Encoder:    Encoder{BufferPool: &p, CompressionLevel: BestSpeed},
		BufferSize: largeSize,
	}).Encode(&bestSpeed, m); err != nil {
		t.Fatalf("pooled encode after compression level change: %v", err)
	}

	if err := (&AdvancedEncoder{
		Encoder:    Encoder{CompressionLevel: BestSpeed},
		BufferSize: largeSize,
	}).Encode(&bestSpeedRef, m); err != nil {
		t.Fatalf("reference encode after compression level change: %v", err)
	}

	if !bytes.Equal(bestSpeed.Bytes(), bestSpeedRef.Bytes()) {
		t.Error("pooled encode after compression level change differs from reference")
	}

	checkReleased()
}

// TestEncoderBufferPoolAcrossFormats checks reuse after filtered and unfiltered encodes.
func TestEncoderBufferPoolAcrossFormats(t *testing.T) {
	paletted := &image.Paletted{
		Pix:    []byte{0, 1, 1, 0},
		Stride: 2,
		Rect:   image.Rect(0, 0, 2, 2),
		Palette: color.Palette{
			color.RGBA{A: 0xff},
			color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff},
		},
	}
	rgba := &image.RGBA{
		Pix: []byte{
			0, 0, 0, 0xff, 0x28, 0, 0x14, 0xff,
			0, 0x28, 0x14, 0xff, 0x28, 0x28, 0x28, 0xff,
		},
		Stride: 8,
		Rect:   image.Rect(0, 0, 2, 2),
	}

	cases := []struct {
		name     string
		img      image.Image
		level    CompressionLevel
		rowSize  int
		noFilter bool
	}{
		{name: "paletted", img: paletted, level: DefaultCompression, rowSize: 2, noFilter: true},
		{name: "rgba", img: rgba, level: DefaultCompression},
		{name: "no compression", img: rgba, level: NoCompression, rowSize: 7, noFilter: true},
		{name: "rgba after no compression", img: rgba, level: DefaultCompression},
	}

	var p pool

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var pooled, reference bytes.Buffer

			if err := (&Encoder{
				BufferPool:       &p,
				CompressionLevel: test.level,
			}).Encode(&pooled, test.img); err != nil {
				t.Fatal(err)
			}

			if test.noFilter {
				buffer := (*encoder)(p.b)
				if len(buffer.buf) != test.rowSize {
					t.Errorf("unfiltered scratch length = %d, want %d", len(buffer.buf), test.rowSize)
				}

				if buffer.pr != nil {
					t.Error("unfiltered encode retained a previous-row slice")
				}

				for i := 1; i < len(buffer.cr); i++ {
					if buffer.cr[i] != nil {
						t.Errorf("unfiltered encode retained candidate row %d", i)
					}
				}
			}

			if err := (&Encoder{CompressionLevel: test.level}).Encode(&reference, test.img); err != nil {
				t.Fatal(err)
			}

			if !bytes.Equal(pooled.Bytes(), reference.Bytes()) {
				t.Error("pooled output differs from unpooled output")
			}
		})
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
