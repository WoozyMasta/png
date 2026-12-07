// Copyright 2009 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package png

import (
	"bufio"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"io"
	"strconv"

	"github.com/klauspost/compress/zlib"
	"github.com/woozymasta/png/internal/simd"
)

const (
	// DefaultCompression uses zlib level 6 (medium speed, medium output).
	DefaultCompression CompressionLevel = 0
	// NoCompression uses no compression (fastest encode, largest output).
	NoCompression CompressionLevel = -1
	// BestSpeed uses the fastest compression algorithm (fastest encode, largest output).
	BestSpeed CompressionLevel = -2
	// BestCompression uses the best compression algorithm (slowest encode, smallest output).
	BestCompression CompressionLevel = -3
	// HuffmanOnly uses only Huffman encoding (no LZ); fastest encode, larger output.
	HuffmanOnly CompressionLevel = -4

	// defaultCompressionLevel is the explicit zlib level used for default and invalid values.
	defaultCompressionLevel = 6
)

// Encoder configures encoding PNG images.
//
// It is a drop-in replacement for the standard library's [image/png.Encoder]:
// the fields have the same names, types and order,
// so both keyed and unkeyed struct literals stay source-compatible after switching the import.
// Options beyond the standard library live on [AdvancedEncoder].
type Encoder struct { // betteralign:ignore
	// CompressionLevel sets the compression level.
	CompressionLevel CompressionLevel

	// BufferPool optionally specifies a buffer pool to get temporary
	// EncoderBuffers when encoding an image.
	BufferPool EncoderBufferPool
}

// AdvancedEncoder configures encoding PNG images with options that go beyond standard library's.
// It embeds [Encoder], so the CompressionLevel and BufferPool fields carry the same meaning.
type AdvancedEncoder struct {
	Encoder

	// BufferSize sets the size in bytes of the bufio.Writer used when writing IDAT chunks.
	// Zero uses the default 32KB.
	BufferSize int
}

// EncoderBufferPool is an interface for getting and returning temporary
// instances of the [EncoderBuffer] struct. This can be used to reuse buffers
// when encoding multiple images.
type EncoderBufferPool interface {
	Get() *EncoderBuffer
	Put(*EncoderBuffer)
}

// EncoderBuffer holds the buffers used for encoding PNG images.
type EncoderBuffer encoder

// encoder holds the state and reusable buffers for one PNG encoding operation.
type encoder struct {
	w           io.Writer
	m           image.Image
	err         error
	zw          *zlib.Writer
	bw          *bufio.Writer
	buf         []uint8
	cr          [nFilter][]uint8
	pr          []uint8
	cb          int
	zwLevel     int
	bufferSize  int
	compression CompressionLevel
	tmp         [4 * 256]byte
	header      [8]byte
	footer      [4]byte
}

// CompressionLevel indicates the compression level.
// Use the named constants or a numeric zlib level 1-9 (1=fast, 9=best).
// DefaultCompression selects zlib level 6; CompressionLevel(5) selects the previous default level.
type CompressionLevel int

// opaquer is implemented by images that can report whether all pixels are opaque.
type opaquer interface {
	Opaque() bool
}

// Write emits b as an IDAT chunk and returns any encoding error.
// It is called by writeIDATs through a [bufio.Writer], not directly by callers.
func (e *encoder) Write(b []byte) (int, error) {
	e.writeChunk(b, "IDAT")

	if e.err != nil {
		return 0, e.err
	}

	return len(b), nil
}

// writeChunk writes a PNG chunk, including its length, name, data, and CRC.
func (e *encoder) writeChunk(b []byte, name string) {
	if e.err != nil {
		return
	}

	n, ok := pngChunkLength(len(b))
	if !ok {
		e.err = UnsupportedError(name + " chunk is too large: " + strconv.Itoa(len(b)))

		return
	}

	binary.BigEndian.PutUint32(e.header[:4], n)

	e.header[4] = name[0]
	e.header[5] = name[1]
	e.header[6] = name[2]
	e.header[7] = name[3]
	// crc32.Update special-cases IEEETable to the hardware-accelerated path,
	// so this matches crc32.NewIEEE() speed without allocating a hash per chunk.
	crc := crc32.Update(0, crc32.IEEETable, e.header[4:8])
	crc = crc32.Update(crc, crc32.IEEETable, b)
	binary.BigEndian.PutUint32(e.footer[:4], crc)

	_, e.err = e.w.Write(e.header[:8])
	if e.err != nil {
		return
	}

	_, e.err = e.w.Write(b)
	if e.err != nil {
		return
	}

	_, e.err = e.w.Write(e.footer[:4])
}

// writeIHDR writes the image header chunk from the encoder's image metadata.
func (e *encoder) writeIHDR() {
	b := e.m.Bounds()
	width := uint32(b.Dx())  //nolint:gosec // G115: encode validates PNG dimensions before writeIHDR.
	height := uint32(b.Dy()) //nolint:gosec // G115: encode validates PNG dimensions before writeIHDR.

	binary.BigEndian.PutUint32(e.tmp[0:4], width)
	binary.BigEndian.PutUint32(e.tmp[4:8], height)

	// Set bit depth and color type.
	switch e.cb {
	case cbG8:
		e.tmp[8] = 8
		e.tmp[9] = ctGrayscale

	case cbTC8:
		e.tmp[8] = 8
		e.tmp[9] = ctTrueColor

	case cbP8:
		e.tmp[8] = 8
		e.tmp[9] = ctPaletted

	case cbP4:
		e.tmp[8] = 4
		e.tmp[9] = ctPaletted

	case cbP2:
		e.tmp[8] = 2
		e.tmp[9] = ctPaletted

	case cbP1:
		e.tmp[8] = 1
		e.tmp[9] = ctPaletted

	case cbTCA8:
		e.tmp[8] = 8
		e.tmp[9] = ctTrueColorAlpha

	case cbG16:
		e.tmp[8] = 16
		e.tmp[9] = ctGrayscale

	case cbTC16:
		e.tmp[8] = 16
		e.tmp[9] = ctTrueColor

	case cbTCA16:
		e.tmp[8] = 16
		e.tmp[9] = ctTrueColorAlpha
	}

	e.tmp[10] = 0 // default compression method
	e.tmp[11] = 0 // default filter method
	e.tmp[12] = 0 // non-interlaced
	e.writeChunk(e.tmp[:13], "IHDR")
}

// writePLTEAndTRNS writes the palette and any required transparency chunk.
func (e *encoder) writePLTEAndTRNS(p color.Palette) {
	if len(p) < 1 || len(p) > 256 {
		e.err = FormatError("bad palette length: " + strconv.Itoa(len(p)))

		return
	}

	last := -1

	for i, c := range p {
		c1 := color.NRGBAModel.Convert(c).(color.NRGBA)
		e.tmp[3*i+0] = c1.R
		e.tmp[3*i+1] = c1.G
		e.tmp[3*i+2] = c1.B

		if c1.A != 0xff {
			last = i
		}

		e.tmp[3*256+i] = c1.A
	}

	e.writeChunk(e.tmp[:3*len(p)], "PLTE")

	if last != -1 {
		e.writeChunk(e.tmp[3*256:3*256+1+last], "tRNS")
	}
}

// writeImage converts, filters, and compresses image rows into w.
func (e *encoder) writeImage(
	w io.Writer,
	m image.Image,
	cb int,
	bitsPerPixel int,
	rowSize int,
	totalSize int,
	level int,
) error {
	if e.zw == nil || e.zwLevel != level {
		zw, err := zlib.NewWriterLevel(w, level)
		if err != nil {
			return err
		}

		e.zw = zw
		e.zwLevel = level
	} else {
		e.zw.Reset(w)
	}

	// cr[*] and pr are the bytes for the current and previous row.
	// cr[0] is unfiltered (or equivalently, filtered with the ftNone filter).
	// cr[ft], for non-zero filter types ft, are buffers for transforming cr[0] under the
	// other PNG filter types. The +1 is for the per-row filter type, at cr[*][0].
	// Filtered images use one backing allocation for all candidate and previous rows.
	// Images without filtering need only the current row.
	b := m.Bounds()
	noFilter := level == zlib.NoCompression || cb == cbP8 || cb == cbP4 || cb == cbP2 || cb == cbP1
	scratchSize := totalSize

	if noFilter {
		scratchSize = rowSize
	}

	if cap(e.buf) < scratchSize {
		e.buf = make([]uint8, scratchSize)
	} else {
		e.buf = e.buf[:scratchSize]
	}

	var pr []byte

	if noFilter {
		e.cr[0] = e.buf[:rowSize:rowSize]
		e.cr[0][0] = ftNone

		for i := 1; i < len(e.cr); i++ {
			e.cr[i] = nil
		}

		e.pr = nil

		// Aliasing pr keeps the shared row rotation below a no-op without a per-row branch.
		pr = e.cr[0]
	} else {
		for i := range e.cr {
			e.cr[i] = e.buf[i*rowSize : (i+1)*rowSize : (i+1)*rowSize]
			e.cr[i][0] = uint8(i)
		}

		e.pr = e.buf[nFilter*rowSize : (nFilter+1)*rowSize : (nFilter+1)*rowSize]
		clear(e.pr)

		pr = e.pr
	}

	cr := e.cr

	gray, _ := m.(*image.Gray)
	rgba, _ := m.(*image.RGBA)
	paletted, _ := m.(*image.Paletted)
	nrgba, _ := m.(*image.NRGBA)
	gray16, _ := m.(*image.Gray16)
	rgba64, _ := m.(*image.RGBA64)
	nrgba64, _ := m.(*image.NRGBA64)

	for y := b.Min.Y; y < b.Max.Y; y++ {
		// Convert from colors to bytes.
		i := 1

		switch cb {
		case cbG8:
			if gray != nil {
				offset := (y - b.Min.Y) * gray.Stride
				copy(cr[0][1:], gray.Pix[offset:offset+b.Dx()])
			} else {
				for x := b.Min.X; x < b.Max.X; x++ {
					c := color.GrayModel.Convert(m.At(x, y)).(color.Gray)
					cr[0][i] = c.Y
					i++
				}
			}

		case cbTC8:
			// We have previously verified that the alpha value is fully opaque.
			cr0 := cr[0]
			stride, pix := 0, []byte(nil)

			if rgba != nil {
				stride, pix = rgba.Stride, rgba.Pix
			} else if nrgba != nil {
				stride, pix = nrgba.Stride, nrgba.Pix
			}

			if stride != 0 {
				// Compact RGBA (4 bytes) to RGB (3 bytes); alpha is opaque.
				j0 := (y - b.Min.Y) * stride
				simd.CompactRGBAToRGB(cr0[1:], pix[j0:j0+b.Dx()*4], b.Dx())
			} else {
				for x := b.Min.X; x < b.Max.X; x++ {
					r, g, b, _ := m.At(x, y).RGBA()
					cr0[i+0] = byte((r >> 8) & 0xff)
					cr0[i+1] = byte((g >> 8) & 0xff)
					cr0[i+2] = byte((b >> 8) & 0xff)
					i += 3
				}
			}

		case cbP8:
			if paletted != nil {
				offset := (y - b.Min.Y) * paletted.Stride
				copy(cr[0][1:], paletted.Pix[offset:offset+b.Dx()])
			} else {
				pi := m.(image.PalettedImage)
				for x := b.Min.X; x < b.Max.X; x++ {
					cr[0][i] = pi.ColorIndexAt(x, y)
					i++
				}
			}

		case cbP4, cbP2, cbP1:
			var (
				a uint8
				c int
			)

			pixelsPerByte := 8 / bitsPerPixel

			if paletted != nil {
				offset := (y - b.Min.Y) * paletted.Stride
				for _, index := range paletted.Pix[offset : offset+b.Dx()] {
					a = a<<uint(bitsPerPixel) | index
					c++

					if c == pixelsPerByte {
						cr[0][i] = a
						i++
						a = 0
						c = 0
					}
				}
			} else {
				pi := m.(image.PalettedImage)
				for x := b.Min.X; x < b.Max.X; x++ {
					a = a<<uint(bitsPerPixel) | pi.ColorIndexAt(x, y)
					c++

					if c == pixelsPerByte {
						cr[0][i] = a
						i++
						a = 0
						c = 0
					}
				}
			}

			if c != 0 {
				for c != pixelsPerByte {
					a <<= uint(bitsPerPixel)
					c++
				}

				cr[0][i] = a
			}

		case cbTCA8:
			if nrgba != nil {
				offset := (y - b.Min.Y) * nrgba.Stride
				copy(cr[0][1:], nrgba.Pix[offset:offset+b.Dx()*4])
			} else if rgba != nil {
				dst := cr[0][1:]
				src := rgba.Pix[rgba.PixOffset(b.Min.X, y):rgba.PixOffset(b.Max.X, y)]

				for ; len(src) >= 4; dst, src = dst[4:], src[4:] {
					d := (*[4]byte)(dst)
					s := (*[4]byte)(src)

					switch s[3] {
					case 0x00:
						d[0] = 0
						d[1] = 0
						d[2] = 0
						d[3] = 0

					case 0xff:
						copy(d[:], s[:])

					default:
						// This code does the same as color.NRGBAModel.Convert(rgba.At(x, y)).(color.NRGBA)
						// but with no extra memory allocations or interface/function call overhead.
						//
						// The multiplier m combines 0x101 (which converts 8-bit color to 16-bit color)
						// and 0xffff (which, when combined with the division-by-a,
						// converts from alpha-premultiplied to non-alpha-premultiplied).
						const m = 0x101 * 0xffff

						a := uint32(s[3]) * 0x101
						d[0] = byte(((uint32(s[0]) * m / a) >> 8) & 0xff)
						d[1] = byte(((uint32(s[1]) * m / a) >> 8) & 0xff)
						d[2] = byte(((uint32(s[2]) * m / a) >> 8) & 0xff)
						d[3] = s[3]
					}
				}
			} else {
				// Convert from image.Image (which is alpha-premultiplied) to PNG's non-alpha-premultiplied.
				for x := b.Min.X; x < b.Max.X; x++ {
					c := color.NRGBAModel.Convert(m.At(x, y)).(color.NRGBA)
					cr[0][i+0] = c.R
					cr[0][i+1] = c.G
					cr[0][i+2] = c.B
					cr[0][i+3] = c.A
					i += 4
				}
			}

		case cbG16:
			if gray16 != nil {
				// image.Gray16.Pix is big-endian Y, exactly the PNG byte order.
				offset := (y - b.Min.Y) * gray16.Stride
				copy(cr[0][1:], gray16.Pix[offset:offset+b.Dx()*2])
			} else {
				for x := b.Min.X; x < b.Max.X; x++ {
					c := color.Gray16Model.Convert(m.At(x, y)).(color.Gray16)
					cr[0][i+0] = byte(c.Y >> 8)
					cr[0][i+1] = byte(c.Y & 0xff)
					i += 2
				}
			}

		case cbTC16:
			// We have previously verified that the alpha value is fully opaque.
			// For both *image.RGBA64 (alpha-premultiplied) and *image.NRGBA64
			// (non-premultiplied) the R/G/B bytes are identical when opaque,
			// so we can drop the 2 alpha bytes of every 8-byte pixel directly.
			var (
				pix    []byte
				stride int
			)

			if rgba64 != nil {
				pix, stride = rgba64.Pix, rgba64.Stride
			} else if nrgba64 != nil {
				pix, stride = nrgba64.Pix, nrgba64.Stride
			}

			if pix != nil {
				cr0 := cr[0]
				j := (y - b.Min.Y) * stride

				for x := 0; x < b.Dx(); x++ {
					cr0[i+0] = pix[j+0]
					cr0[i+1] = pix[j+1]
					cr0[i+2] = pix[j+2]
					cr0[i+3] = pix[j+3]
					cr0[i+4] = pix[j+4]
					cr0[i+5] = pix[j+5]
					i += 6
					j += 8
				}
			} else {
				for x := b.Min.X; x < b.Max.X; x++ {
					r, g, b, _ := m.At(x, y).RGBA()
					cr[0][i+0] = byte((r >> 8) & 0xff)
					cr[0][i+1] = byte(r & 0xff)
					cr[0][i+2] = byte((g >> 8) & 0xff)
					cr[0][i+3] = byte(g & 0xff)
					cr[0][i+4] = byte((b >> 8) & 0xff)
					cr[0][i+5] = byte(b & 0xff)
					i += 6
				}
			}

		case cbTCA16:
			if nrgba64 != nil {
				// image.NRGBA64.Pix is already non-premultiplied big-endian RGBA,
				// exactly the PNG byte order.
				offset := (y - b.Min.Y) * nrgba64.Stride
				copy(cr[0][1:], nrgba64.Pix[offset:offset+b.Dx()*8])
			} else if rgba64 != nil {
				// image.RGBA64.Pix is premultiplied big-endian RGBA.
				dst := cr[0][i:]
				src := rgba64.Pix[rgba64.PixOffset(b.Min.X, y):rgba64.PixOffset(b.Max.X, y)]

				for len(src) >= 8 {
					d := (*[8]byte)(dst)
					s := (*[8]byte)(src)
					a := uint16(s[6])<<8 | uint16(s[7])

					switch a {
					case 0:
						clear(d[:])

					case 0xffff:
						copy(d[:], s[:])

					default:
						// Match color.NRGBA64Model.Convert without per-pixel model conversion.
						r := uint16(s[0])<<8 | uint16(s[1])
						g := uint16(s[2])<<8 | uint16(s[3])
						b := uint16(s[4])<<8 | uint16(s[5])

						r = uint16((uint32(r) * 0xffff / uint32(a)) & 0xffff)
						g = uint16((uint32(g) * 0xffff / uint32(a)) & 0xffff)
						b = uint16((uint32(b) * 0xffff / uint32(a)) & 0xffff)

						d[0], d[1] = byte(r>>8), byte(r&0xff)
						d[2], d[3] = byte(g>>8), byte(g&0xff)
						d[4], d[5] = byte(b>>8), byte(b&0xff)
						d[6], d[7] = s[6], s[7]
					}

					dst = dst[8:]
					src = src[8:]
				}
			} else {
				// Convert from image.Image (which is alpha-premultiplied) to PNG's non-alpha-premultiplied.
				for x := b.Min.X; x < b.Max.X; x++ {
					c := color.NRGBA64Model.Convert(m.At(x, y)).(color.NRGBA64)
					cr[0][i+0] = byte(c.R >> 8)
					cr[0][i+1] = byte(c.R & 0xff)
					cr[0][i+2] = byte(c.G >> 8)
					cr[0][i+3] = byte(c.G & 0xff)
					cr[0][i+4] = byte(c.B >> 8)
					cr[0][i+5] = byte(c.B & 0xff)
					cr[0][i+6] = byte(c.A >> 8)
					cr[0][i+7] = byte(c.A & 0xff)
					i += 8
				}
			}
		}

		// Apply the filter.
		// Skip filter for NoCompression and paletted images (cbP8) as
		// "filters are rarely useful on palette images" and will result
		// in larger files (see http://www.libpng.org/pub/png/book/chapter09.html).
		f := ftNone

		if !noFilter {
			// Since we skip paletted images we don't have to worry about
			// bitsPerPixel not being a multiple of 8
			bpp := bitsPerPixel / 8
			f = filter(&cr, pr, bpp)
		}

		// Write the compressed bytes.
		if _, err := e.zw.Write(cr[f]); err != nil {
			return err
		}

		// The current row for y is the previous row for y+1.
		pr, cr[0] = cr[0], pr
	}

	return e.zw.Close()
}

// writeIDATs writes the compressed image data to one or more IDAT chunks.
func (e *encoder) writeIDATs(bitsPerPixel, rowSize, totalSize int) {
	if e.err != nil {
		return
	}

	size := e.bufferSize
	if size <= 0 {
		size = 1 << 15
	}

	// A bw reused from a pool keeps its original buffer size across encodes,
	// so recreate it when BufferSize changes; otherwise the cheap Reset suffices.
	if e.bw == nil || e.bw.Size() != size {
		e.bw = bufio.NewWriterSize(e, size)
	} else {
		e.bw.Reset(e)
	}

	e.err = e.writeImage(
		e.bw,
		e.m,
		e.cb,
		bitsPerPixel,
		rowSize,
		totalSize,
		levelToZlib(e.compression),
	)
	if e.err != nil {
		return
	}

	e.err = e.bw.Flush()
}

// writeIEND writes the final IEND chunk.
func (e *encoder) writeIEND() { e.writeChunk(nil, "IEND") }

// Encode writes the Image m to w in PNG format.
// Any Image may be encoded, but images that are not [image.NRGBA] might be encoded lossily.
func Encode(w io.Writer, m image.Image) error {
	var e Encoder

	return e.Encode(w, m)
}

// Encode writes the Image m to w in PNG format.
func (enc *Encoder) Encode(w io.Writer, m image.Image) error {
	return encode(w, m, enc.CompressionLevel, enc.BufferPool, 0)
}

// Encode writes the Image m to w in PNG format.
func (enc *AdvancedEncoder) Encode(w io.Writer, m image.Image) error {
	return encode(w, m, enc.CompressionLevel, enc.BufferPool, enc.BufferSize)
}

// opaque reports whether every pixel in m has full opacity.
func opaque(m image.Image) bool {
	if o, ok := m.(opaquer); ok {
		return o.Opaque()
	}

	b := m.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := m.At(x, y).RGBA()
			if a != 0xffff {
				return false
			}
		}
	}

	return true
}

// abs8 returns the magnitude of d interpreted as a signed 8-bit difference.
func abs8(d uint8) int {
	if d < 128 {
		return int(d)
	}

	return 256 - int(d)
}

// filter selects and applies the PNG filter with the lowest byte-difference score.
// It returns the filter index and the corresponding filtered row in cr.
func filter(cr *[nFilter][]byte, pr []byte, bpp int) int {
	// We try all five filter types, and pick the one that minimizes the sum of absolute differences.
	// This is the same heuristic that libpng uses, although the filters are attempted in order of
	// estimated most likely to be minimal (ftUp, ftPaeth, ftNone, ftSub, ftAverage),
	// rather than in their enumeration order (ftNone, ftSub, ftUp, ftAverage, ftPaeth).
	cdat0 := cr[0][1:]
	cdat1 := cr[1][1:]
	cdat2 := cr[2][1:]
	cdat3 := cr[3][1:]
	cdat4 := cr[4][1:]
	pdat := pr[1:]
	n := len(cdat0)

	// The up filter is the unconditional baseline:
	// unlike the other candidates it has no early-out,
	// so it always scans the whole row and dominates filter()'s cost.
	// The SIMD kernel writes cdat2[i] = cdat0[i] - pdat[i]
	// and returns the abs8 sum in a single pass.
	best := simd.SubAndSumAbs(cdat2, cdat0, pdat)
	filter := ftUp

	// The Paeth filter.
	sum := 0

	for i := range bpp {
		cdat4[i] = cdat0[i] - pdat[i]
		sum += abs8(cdat4[i])
	}

	for i := bpp; i < n; i++ {
		cdat4[i] = cdat0[i] - paeth(cdat0[i-bpp], pdat[i], pdat[i-bpp])
		sum += abs8(cdat4[i])

		if sum >= best {
			break
		}
	}

	if sum < best {
		best = sum
		filter = ftPaeth
	}

	// The none filter.
	sum = 0
	for i := range n {
		sum += abs8(cdat0[i])
		if sum >= best {
			break
		}
	}

	if sum < best {
		best = sum
		filter = ftNone
	}

	// The sub filter.
	sum = 0

	for i := range bpp {
		cdat1[i] = cdat0[i]
		sum += abs8(cdat1[i])
	}

	for i := bpp; i < n; i++ {
		cdat1[i] = cdat0[i] - cdat0[i-bpp]
		sum += abs8(cdat1[i])

		if sum >= best {
			break
		}
	}

	if sum < best {
		best = sum
		filter = ftSub
	}

	// The average filter.
	sum = 0

	for i := range bpp {
		cdat3[i] = cdat0[i] - pdat[i]/2
		sum += abs8(cdat3[i])
	}

	for i := bpp; i < n; i++ {
		cdat3[i] = cdat0[i] - average8(cdat0[i-bpp], pdat[i])
		sum += abs8(cdat3[i])

		if sum >= best {
			break
		}
	}

	if sum < best {
		filter = ftAverage
	}

	return filter
}

// levelToZlib maps a CompressionLevel to its zlib equivalent.
// Zero and invalid values use the package's explicit default compression level.
func levelToZlib(l CompressionLevel) int {
	switch l {
	case DefaultCompression:
		return defaultCompressionLevel

	case NoCompression:
		return zlib.NoCompression

	case BestSpeed:
		return zlib.BestSpeed

	case BestCompression:
		return zlib.BestCompression

	case HuffmanOnly:
		return zlib.HuffmanOnly

	default:
		if l >= 1 && l <= 9 {
			return int(l)
		}

		return defaultCompressionLevel
	}
}

// uint32FromInt converts a non-negative int when it fits in uint32.
func uint32FromInt(value int) (uint32, bool) {
	if value < 0 {
		return 0, false
	}

	unsigned := uint64(value)
	if unsigned > uint64(^uint32(0)) {
		return 0, false
	}

	return uint32(unsigned), true
}

// pngChunkLength converts a slice length when it fits the PNG 31-bit limit.
func pngChunkLength(size int) (uint32, bool) {
	if size < 0 || uint64(size) > uint64(maxChunkLength) {
		return 0, false
	}

	return uint32(size), true
}

// bitsPerPixelFor returns the PNG row bit depth for a selected color type.
func bitsPerPixelFor(cb int) int {
	switch cb {
	case cbG8, cbP8:
		return 8

	case cbTC8:
		return 24

	case cbP4:
		return 4

	case cbP2:
		return 2

	case cbP1:
		return 1

	case cbTCA8:
		return 32

	case cbTC16:
		return 48

	case cbTCA16:
		return 64

	case cbG16:
		return 16

	default:
		return 0
	}
}

// rowBufferSize returns the encoded row size and scratch allocation size.
func rowBufferSize(width, bitsPerPixel int) (int, int, error) {
	if width <= 0 || bitsPerPixel <= 0 {
		return 0, 0, UnsupportedError("image row size exceeds platform limits")
	}

	const maxInt64 = int64(1<<63 - 1)

	width64 := int64(width)
	bitsPerPixel64 := int64(bitsPerPixel)

	if width64 > (maxInt64-7)/bitsPerPixel64 {
		return 0, 0, UnsupportedError("image row size exceeds platform limits")
	}

	pixelRowSize := (width64*bitsPerPixel64 + 7) / 8
	rowSize := pixelRowSize + 1
	filterCount := int64(nFilter + 1)

	if rowSize > maxInt64/filterCount {
		return 0, 0, UnsupportedError("image row size exceeds platform limits")
	}

	totalSize := rowSize * filterCount
	maxInt := int64(int(^uint(0) >> 1))

	if pixelRowSize > maxInt/128 || rowSize > maxInt || totalSize > maxInt {
		return 0, 0, UnsupportedError("image row size exceeds platform limits")
	}

	return int(rowSize), int(totalSize), nil
}

// encode is the shared implementation behind Encoder.Encode and
// AdvancedEncoder.Encode. bufferSize <= 0 selects the default IDAT buffer size.
func encode(w io.Writer, m image.Image, level CompressionLevel, pool EncoderBufferPool, bufferSize int) error {
	// Obviously, negative widths and heights are invalid. Furthermore,
	// the PNG spec section 11.2.2 says that zero is invalid. Excessively large images are also rejected.
	mw, mh := int64(m.Bounds().Dx()), int64(m.Bounds().Dy())
	if mw <= 0 || mh <= 0 || mw >= 1<<32 || mh >= 1<<32 {
		return FormatError("invalid image size: " + strconv.FormatInt(mw, 10) + "x" + strconv.FormatInt(mh, 10))
	}

	if mw > 1<<31-1 || mh > 1<<31-1 {
		return UnsupportedError("image dimensions exceed PNG limits")
	}

	if bufferSize > int(maxChunkLength) {
		return UnsupportedError("IDAT buffer size exceeds PNG chunk limit")
	}

	var pal color.Palette

	// cbP8 encoding needs PalettedImage's ColorIndexAt method.
	if _, ok := m.(image.PalettedImage); ok {
		pal, _ = m.ColorModel().(color.Palette)
	}

	cb := 0

	if pal != nil {
		if len(pal) <= 2 {
			cb = cbP1
		} else if len(pal) <= 4 {
			cb = cbP2
		} else if len(pal) <= 16 {
			cb = cbP4
		} else {
			cb = cbP8
		}
	} else {
		switch m.ColorModel() {
		case color.GrayModel:
			cb = cbG8

		case color.Gray16Model:
			cb = cbG16

		case color.RGBAModel, color.NRGBAModel, color.AlphaModel:
			if opaque(m) {
				cb = cbTC8
			} else {
				cb = cbTCA8
			}

		default:
			if opaque(m) {
				cb = cbTC16
			} else {
				cb = cbTCA16
			}
		}
	}

	bitsPerPixel := bitsPerPixelFor(cb)

	rowSize, totalSize, err := rowBufferSize(int(mw), bitsPerPixel)
	if err != nil {
		return err
	}

	var e *encoder

	if pool != nil {
		buffer := pool.Get()
		e = (*encoder)(buffer)
	}

	if e == nil {
		e = &encoder{}
	}

	if pool != nil {
		defer func() {
			e.m = nil
			e.w = nil
			e.err = nil
			pool.Put((*EncoderBuffer)(e))
		}()
	}

	e.w = w
	e.m = m
	e.cb = cb
	e.compression = level
	e.bufferSize = bufferSize

	_, e.err = io.WriteString(w, pngHeader)
	e.writeIHDR()

	if pal != nil {
		e.writePLTEAndTRNS(pal)
	}

	e.writeIDATs(bitsPerPixel, rowSize, totalSize)
	e.writeIEND()

	return e.err
}
