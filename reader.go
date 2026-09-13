// Copyright 2009 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package png implements a PNG image decoder and encoder.
//
// The PNG specification is at https://www.w3.org/TR/PNG/.
package png

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"image"
	"image/color"
	"io"

	"github.com/klauspost/compress/zlib"
	"github.com/woozymasta/png/internal/simd"
)

// Color type, as per the PNG spec.
const (
	ctGrayscale      = 0
	ctTrueColor      = 2
	ctPaletted       = 3
	ctGrayscaleAlpha = 4
	ctTrueColorAlpha = 6
)

// A cb is a combination of color type and bit depth.
const (
	cbInvalid = iota
	cbG1
	cbG2
	cbG4
	cbG8
	cbGA8
	cbTC8
	cbP1
	cbP2
	cbP4
	cbP8
	cbTCA8
	cbG16
	cbGA16
	cbTC16
	cbTCA16
)

// Filter type, as per the PNG spec.
const (
	ftNone    = 0
	ftSub     = 1
	ftUp      = 2
	ftAverage = 3
	ftPaeth   = 4
	nFilter   = 5
)

// Interlace type.
const (
	itNone  = 0
	itAdam7 = 1
)

// Decoding stage.
// The PNG specification says that the IHDR, PLTE (if present), tRNS (if present),
// IDAT and IEND chunks must appear in that order.
// There may be multiple IDAT chunks, and IDAT chunks must be sequential
// (i.e. they may not have any other chunks between them).
// https://www.w3.org/TR/PNG/#5ChunkOrdering
const (
	dsStart = iota
	dsSeenIHDR
	dsSeenPLTE
	dsSeentRNS
	dsSeenIDAT
	dsSeenIEND
)

// pngHeader is the eight-byte signature that starts every PNG stream.
const pngHeader = "\x89PNG\r\n\x1a\n"

// interlacing defines Adam7 interlacing, with 7 passes of reduced images.
// See https://www.w3.org/TR/PNG/#8Interlace
var interlacing = []interlaceScan{
	{8, 8, 0, 0},
	{8, 8, 4, 0},
	{4, 8, 0, 4},
	{4, 4, 2, 0},
	{2, 4, 0, 2},
	{2, 2, 1, 0},
	{1, 2, 0, 1},
}

// chunkOrderError reports a PNG chunk that appears outside its permitted order.
var chunkOrderError = FormatError("chunk out of order")

// interlaceScan defines the placement and size of a pass for Adam7 interlacing.
type interlaceScan struct {
	xFactor, yFactor, xOffset, yOffset int
}

// DecoderBufferPool is an interface for getting
// and returning temporary byte slices when decoding multiple images.
// Used to reduce allocations when decoding many PNGs.
type DecoderBufferPool interface {
	Get(size int) []byte
	Put([]byte)
}

// Decoder optionally provides a buffer pool for decoding multiple images.
type Decoder struct {
	BufferPool DecoderBufferPool
}

// decoder holds the state for parsing and decoding one PNG stream.
type decoder struct {
	r             io.Reader
	img           image.Image
	crc           hash.Hash32
	bufferPool    DecoderBufferPool
	palette       color.Palette
	width, height int
	depth         int
	cb            int
	stage         int
	interlace     int
	idatLength    uint32
	tmp           [3 * 256]byte
	transparent   [6]byte

	// useTransparent and transparent are used for grayscale
	// and truecolor transparency, as opposed to palette transparency.
	useTransparent bool
}

// A FormatError reports that the input is not a valid PNG.
type FormatError string

// An UnsupportedError reports that the input uses a valid but unimplemented PNG feature.
type UnsupportedError string

// Error returns the prefixed message for an invalid PNG format.
func (e FormatError) Error() string { return "png: invalid format: " + string(e) }

// Error returns the prefixed message for an unsupported PNG feature.
func (e UnsupportedError) Error() string { return "png: unsupported feature: " + string(e) }

/*
Read presents one or more IDAT chunks as one continuous stream
(minus the intermediate chunk headers and footers).
If the PNG data looked like:

	... len0 IDAT xxx crc0 len1 IDAT yy crc1 len2 IEND crc2

then this reader presents xxxyy.
For well-formed PNG data, the decoder state immediately
before the first Read call is that d.r is positioned
between the first IDAT and xxx, and the decoder state immediately
after the last Read call is that d.r is positioned between yy and crc1.
*/
func (d *decoder) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	for d.idatLength == 0 {
		// We have exhausted an IDAT chunk. Verify the checksum of that chunk.
		if err := d.verifyChecksum(); err != nil {
			return 0, err
		}

		// Read the length and chunk type of the next chunk, and check that
		// it is an IDAT chunk.
		if _, err := io.ReadFull(d.r, d.tmp[:8]); err != nil {
			return 0, err
		}

		d.idatLength = binary.BigEndian.Uint32(d.tmp[:4])
		if string(d.tmp[4:8]) != "IDAT" {
			return 0, FormatError("not enough pixel data")
		}

		d.crc.Reset()

		if _, err := d.crc.Write(d.tmp[4:8]); err != nil {
			return 0, err
		}
	}

	if int(d.idatLength) < 0 {
		return 0, UnsupportedError("IDAT chunk length overflow")
	}

	readLength := min(len(p), int(d.idatLength))
	n, err := d.r.Read(p[:readLength])
	n32, ok := uint32FromInt(n)

	if !ok || n > readLength || n32 > d.idatLength {
		return 0, FormatError("invalid IDAT read count")
	}

	if _, crcErr := d.crc.Write(p[:n]); crcErr != nil {
		return n, crcErr
	}

	d.idatLength -= n32

	return n, err
}

// parseIHDR validates the image header and initializes its dimensions and color type.
func (d *decoder) parseIHDR(length uint32) error {
	if length != 13 {
		return FormatError("bad IHDR length")
	}

	if _, err := io.ReadFull(d.r, d.tmp[:13]); err != nil {
		return err
	}

	if _, err := d.crc.Write(d.tmp[:13]); err != nil {
		return err
	}

	if d.tmp[10] != 0 {
		return UnsupportedError("compression method")
	}

	if d.tmp[11] != 0 {
		return UnsupportedError("filter method")
	}

	if d.tmp[12] != itNone && d.tmp[12] != itAdam7 {
		return FormatError("invalid interlace method")
	}

	d.interlace = int(d.tmp[12])

	w32 := binary.BigEndian.Uint32(d.tmp[0:4])
	h32 := binary.BigEndian.Uint32(d.tmp[4:8])

	if w32 == 0 || h32 == 0 || w32 > 1<<31-1 || h32 > 1<<31-1 {
		return FormatError("non-positive dimension")
	}

	w, h := int32(w32), int32(h32)

	nPixels64 := int64(w) * int64(h)
	nPixels := int(nPixels64)

	if nPixels64 != int64(nPixels) {
		return UnsupportedError("dimension overflow")
	}

	// There can be up to 8 bytes per pixel, for 16 bits per channel RGBA.
	if nPixels != (nPixels*8)/8 {
		return UnsupportedError("dimension overflow")
	}

	d.cb = cbInvalid
	d.depth = int(d.tmp[8])

	switch d.depth {
	case 1:
		switch d.tmp[9] {
		case ctGrayscale:
			d.cb = cbG1

		case ctPaletted:
			d.cb = cbP1
		}

	case 2:
		switch d.tmp[9] {
		case ctGrayscale:
			d.cb = cbG2

		case ctPaletted:
			d.cb = cbP2
		}

	case 4:
		switch d.tmp[9] {
		case ctGrayscale:
			d.cb = cbG4

		case ctPaletted:
			d.cb = cbP4
		}

	case 8:
		switch d.tmp[9] {
		case ctGrayscale:
			d.cb = cbG8

		case ctTrueColor:
			d.cb = cbTC8

		case ctPaletted:
			d.cb = cbP8

		case ctGrayscaleAlpha:
			d.cb = cbGA8

		case ctTrueColorAlpha:
			d.cb = cbTCA8
		}

	case 16:
		switch d.tmp[9] {
		case ctGrayscale:
			d.cb = cbG16

		case ctTrueColor:
			d.cb = cbTC16

		case ctGrayscaleAlpha:
			d.cb = cbGA16

		case ctTrueColorAlpha:
			d.cb = cbTCA16
		}
	}

	if d.cb == cbInvalid {
		return UnsupportedError(fmt.Sprintf("bit depth %d, color type %d", d.tmp[8], d.tmp[9]))
	}

	d.width, d.height = int(w), int(h)

	return d.verifyChecksum()
}

// parsePLTE reads and validates the palette chunk.
func (d *decoder) parsePLTE(length uint32) error {
	np := int(length / 3) // The number of palette entries.
	if length%3 != 0 || np <= 0 || np > 256 || np > 1<<uint(d.depth) {
		return FormatError("bad PLTE length")
	}

	n, err := io.ReadFull(d.r, d.tmp[:3*np])
	if err != nil {
		return err
	}

	if _, err := d.crc.Write(d.tmp[:n]); err != nil {
		return err
	}

	switch d.cb {
	case cbP1, cbP2, cbP4, cbP8:
		d.palette = make(color.Palette, 256)
		for i := range np {
			d.palette[i] = color.RGBA{d.tmp[3*i+0], d.tmp[3*i+1], d.tmp[3*i+2], 0xff}
		}

		for i := np; i < 256; i++ {
			// Initialize the rest of the palette to opaque black.
			// The spec (section 11.2.3) says that
			// "any out-of-range pixel value found in the image data is an error",
			// but some real-world PNG files have out-of-range pixel values.
			// We fall back to opaque black, the same as libpng 1.5.13;
			// ImageMagick 6.5.7 returns an error.
			d.palette[i] = color.RGBA{0x00, 0x00, 0x00, 0xff}
		}

		d.palette = d.palette[:np]

	case cbTC8, cbTCA8, cbTC16, cbTCA16:
		// As per the PNG spec, a PLTE chunk is optional
		// (and for practical purposes, ignorable) for the ctTrueColor
		// and ctTrueColorAlpha color types (section 4.1.2).
	default:
		return FormatError("PLTE, color type mismatch")
	}

	return d.verifyChecksum()
}

// parsetRNS reads transparency data for the current color type.
func (d *decoder) parsetRNS(length uint32) error {
	switch d.cb {
	case cbG1, cbG2, cbG4, cbG8, cbG16:
		if length != 2 {
			return FormatError("bad tRNS length")
		}

		n, err := io.ReadFull(d.r, d.tmp[:length])
		if err != nil {
			return err
		}

		if _, err := d.crc.Write(d.tmp[:n]); err != nil {
			return err
		}

		copy(d.transparent[:], d.tmp[:length])

		switch d.cb {
		case cbG1:
			d.transparent[1] *= 0xff

		case cbG2:
			d.transparent[1] *= 0x55

		case cbG4:
			d.transparent[1] *= 0x11
		}

		d.useTransparent = true

	case cbTC8, cbTC16:
		if length != 6 {
			return FormatError("bad tRNS length")
		}

		n, err := io.ReadFull(d.r, d.tmp[:length])
		if err != nil {
			return err
		}

		if _, err := d.crc.Write(d.tmp[:n]); err != nil {
			return err
		}

		copy(d.transparent[:], d.tmp[:length])

		d.useTransparent = true

	case cbP1, cbP2, cbP4, cbP8:
		if length > 256 {
			return FormatError("bad tRNS length")
		}

		n, err := io.ReadFull(d.r, d.tmp[:length])
		if err != nil {
			return err
		}

		if _, err := d.crc.Write(d.tmp[:n]); err != nil {
			return err
		}

		if len(d.palette) < n {
			d.palette = d.palette[:n]
		}

		for i := range n {
			rgba := d.palette[i].(color.RGBA)
			d.palette[i] = color.NRGBA{rgba.R, rgba.G, rgba.B, d.tmp[i]}
		}

	default:
		return FormatError("tRNS, color type mismatch")
	}

	return d.verifyChecksum()
}

// decode decodes the IDAT data into an image.
func (d *decoder) decode() (image.Image, error) {
	r, err := zlib.NewReader(d)
	if err != nil {
		return nil, err
	}

	defer func() { _ = r.Close() }()

	var img image.Image

	switch d.interlace {
	case itNone:
		img, err = d.readImagePass(r, 0, false)
		if err != nil {
			return nil, err
		}

	case itAdam7:
		// Allocate a blank image of the full size.
		img, err = d.readImagePass(nil, 0, true)
		if err != nil {
			return nil, err
		}

		for pass := range 7 {
			imagePass, err := d.readImagePass(r, pass, false)
			if err != nil {
				return nil, err
			}

			if imagePass != nil {
				d.mergePassInto(img, imagePass, pass)
			}
		}

	default:
		return nil, UnsupportedError("interlace method")
	}

	// Check for EOF, to verify the zlib checksum.
	n := 0
	for i := 0; n == 0 && err == nil; i++ {
		if i == 100 {
			return nil, io.ErrNoProgress
		}

		n, err = r.Read(d.tmp[:1])
	}

	if err != nil && !errors.Is(err, io.EOF) {
		return nil, FormatError(err.Error())
	}

	if n != 0 || d.idatLength != 0 {
		return nil, FormatError("too much pixel data")
	}

	return img, nil
}

// readImagePass reads a single image pass, sized according to the pass number.
func (d *decoder) readImagePass(r io.Reader, pass int, allocateOnly bool) (image.Image, error) {
	bitsPerPixel := 0
	pixOffset := 0

	var (
		gray     *image.Gray
		rgba     *image.RGBA
		paletted *image.Paletted
		nrgba    *image.NRGBA
		gray16   *image.Gray16
		rgba64   *image.RGBA64
		nrgba64  *image.NRGBA64
		img      image.Image
	)

	width, height := d.width, d.height

	if d.interlace == itAdam7 && !allocateOnly {
		p := interlacing[pass]
		// Add the multiplication factor and subtract one, effectively rounding up.
		width = (width - p.xOffset + p.xFactor - 1) / p.xFactor
		height = (height - p.yOffset + p.yFactor - 1) / p.yFactor
		// A PNG image can't have zero width or height, but for an interlaced
		// image, an individual pass might have zero width or height. If so, we
		// shouldn't even read a per-row filter type byte, so return early.
		if width == 0 || height == 0 {
			return nil, nil
		}
	}

	switch d.cb {
	case cbG1, cbG2, cbG4, cbG8:
		bitsPerPixel = d.depth
		if d.useTransparent {
			nrgba = image.NewNRGBA(image.Rect(0, 0, width, height))
			img = nrgba
		} else {
			gray = image.NewGray(image.Rect(0, 0, width, height))
			img = gray
		}

	case cbGA8:
		bitsPerPixel = 16
		nrgba = image.NewNRGBA(image.Rect(0, 0, width, height))
		img = nrgba

	case cbTC8:
		bitsPerPixel = 24

		if d.useTransparent {
			nrgba = image.NewNRGBA(image.Rect(0, 0, width, height))
			img = nrgba
		} else {
			rgba = image.NewRGBA(image.Rect(0, 0, width, height))
			img = rgba
		}

	case cbP1, cbP2, cbP4, cbP8:
		bitsPerPixel = d.depth
		paletted = image.NewPaletted(image.Rect(0, 0, width, height), d.palette)
		img = paletted

	case cbTCA8:
		bitsPerPixel = 32
		nrgba = image.NewNRGBA(image.Rect(0, 0, width, height))
		img = nrgba

	case cbG16:
		bitsPerPixel = 16

		if d.useTransparent {
			nrgba64 = image.NewNRGBA64(image.Rect(0, 0, width, height))
			img = nrgba64
		} else {
			gray16 = image.NewGray16(image.Rect(0, 0, width, height))
			img = gray16
		}

	case cbGA16:
		bitsPerPixel = 32
		nrgba64 = image.NewNRGBA64(image.Rect(0, 0, width, height))
		img = nrgba64

	case cbTC16:
		bitsPerPixel = 48

		if d.useTransparent {
			nrgba64 = image.NewNRGBA64(image.Rect(0, 0, width, height))
			img = nrgba64
		} else {
			rgba64 = image.NewRGBA64(image.Rect(0, 0, width, height))
			img = rgba64
		}

	case cbTCA16:
		bitsPerPixel = 64
		nrgba64 = image.NewNRGBA64(image.Rect(0, 0, width, height))
		img = nrgba64
	}

	if allocateOnly {
		return img, nil
	}

	bytesPerPixel := (bitsPerPixel + 7) / 8

	// The +1 is for the per-row filter type, which is at cr[0].
	rowSize := 1 + (int64(bitsPerPixel)*int64(width)+7)/8
	if rowSize != int64(int(rowSize)) {
		return nil, UnsupportedError("dimension overflow")
	}

	rs := int(rowSize)

	var cr, pr []byte

	if d.bufferPool != nil {
		cr = d.bufferPool.Get(rs)
		if len(cr) < rs {
			cr = append(cr, make([]byte, rs-len(cr))...)
		}

		cr = cr[:rs]
		pr = d.bufferPool.Get(rs)

		if len(pr) < rs {
			pr = append(pr, make([]byte, rs-len(pr))...)
		}

		pr = pr[:rs]
		// The first row of each pass must treat the previous row as all zeroes (PNG spec, filtering).
		// A pooled buffer may hold stale bytes, so clear pr;
		// cr is fully overwritten by io.ReadFull each row.
		clear(pr)

		defer func() {
			d.bufferPool.Put(cr)
			d.bufferPool.Put(pr)
		}()
	} else {
		cr = make([]byte, rowSize)
		pr = make([]byte, rowSize)
	}

	for y := 0; y < height; y++ {
		// Read the decompressed bytes.
		_, err := io.ReadFull(r, cr)
		if err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil, FormatError("not enough pixel data")
			}

			return nil, err
		}

		// Apply the filter.
		cdat := cr[1:]
		pdat := pr[1:]

		switch cr[0] {
		case ftNone:
			// No-op.
		case ftSub:
			for i := bytesPerPixel; i < len(cdat); i++ {
				cdat[i] += cdat[i-bytesPerPixel]
			}

		case ftUp:
			// cdat[i] += pdat[i]; pdat is the already-reconstructed previous row,
			// so there is no intra-row dependency (SIMD-friendly).
			simd.AddInto(cdat, pdat)

		case ftAverage:
			// The first column has no column to the left of it, so it is a special case.
			// We know that the first column exists
			// because we check above that width != 0, and so len(cdat) != 0.
			for i := range bytesPerPixel {
				cdat[i] += pdat[i] / 2
			}

			for i := bytesPerPixel; i < len(cdat); i++ {
				cdat[i] += average8(cdat[i-bytesPerPixel], pdat[i])
			}

		case ftPaeth:
			filterPaeth(cdat, pdat, bytesPerPixel)

		default:
			return nil, FormatError("bad filter type")
		}

		// Convert from bytes to colors.
		switch d.cb {
		case cbG1:
			if d.useTransparent {
				ty := d.transparent[1]
				pix, i := nrgba.Pix, pixOffset

				for x := 0; x < width; x += 8 {
					b := cdat[x/8]
					for x2 := 0; x2 < 8 && x+x2 < width; x2++ {
						ycol := (b >> 7) * 0xff
						acol := uint8(0xff)

						if ycol == ty {
							acol = 0x00
						}

						pix[i+0], pix[i+1], pix[i+2], pix[i+3] = ycol, ycol, ycol, acol
						i += 4
						b <<= 1
					}
				}

				pixOffset += nrgba.Stride
			} else {
				pix, i := gray.Pix, pixOffset

				for x := 0; x < width; x += 8 {
					b := cdat[x/8]
					for x2 := 0; x2 < 8 && x+x2 < width; x2++ {
						pix[i] = (b >> 7) * 0xff
						i++
						b <<= 1
					}
				}

				pixOffset += gray.Stride
			}

		case cbG2:
			if d.useTransparent {
				ty := d.transparent[1]
				pix, i := nrgba.Pix, pixOffset

				for x := 0; x < width; x += 4 {
					b := cdat[x/4]
					for x2 := 0; x2 < 4 && x+x2 < width; x2++ {
						ycol := (b >> 6) * 0x55
						acol := uint8(0xff)

						if ycol == ty {
							acol = 0x00
						}

						pix[i+0], pix[i+1], pix[i+2], pix[i+3] = ycol, ycol, ycol, acol
						i += 4
						b <<= 2
					}
				}

				pixOffset += nrgba.Stride
			} else {
				pix, i := gray.Pix, pixOffset

				for x := 0; x < width; x += 4 {
					b := cdat[x/4]
					for x2 := 0; x2 < 4 && x+x2 < width; x2++ {
						pix[i] = (b >> 6) * 0x55
						i++
						b <<= 2
					}
				}

				pixOffset += gray.Stride
			}

		case cbG4:
			if d.useTransparent {
				ty := d.transparent[1]
				pix, i := nrgba.Pix, pixOffset

				for x := 0; x < width; x += 2 {
					b := cdat[x/2]
					for x2 := 0; x2 < 2 && x+x2 < width; x2++ {
						ycol := (b >> 4) * 0x11
						acol := uint8(0xff)

						if ycol == ty {
							acol = 0x00
						}

						pix[i+0], pix[i+1], pix[i+2], pix[i+3] = ycol, ycol, ycol, acol
						i += 4
						b <<= 4
					}
				}

				pixOffset += nrgba.Stride
			} else {
				pix, i := gray.Pix, pixOffset

				for x := 0; x < width; x += 2 {
					b := cdat[x/2]
					for x2 := 0; x2 < 2 && x+x2 < width; x2++ {
						pix[i] = (b >> 4) * 0x11
						i++
						b <<= 4
					}
				}

				pixOffset += gray.Stride
			}

		case cbG8:
			if d.useTransparent {
				ty := d.transparent[1]
				pix, i := nrgba.Pix, pixOffset

				for x := 0; x < width; x++ {
					ycol := cdat[x]
					acol := uint8(0xff)

					if ycol == ty {
						acol = 0x00
					}

					pix[i+0], pix[i+1], pix[i+2], pix[i+3] = ycol, ycol, ycol, acol
					i += 4
				}

				pixOffset += nrgba.Stride
			} else {
				copy(gray.Pix[pixOffset:], cdat)

				pixOffset += gray.Stride
			}

		case cbGA8:
			pix, i := nrgba.Pix, pixOffset

			for x := 0; x < width; x++ {
				ycol := cdat[2*x+0]
				pix[i+0], pix[i+1], pix[i+2], pix[i+3] = ycol, ycol, ycol, cdat[2*x+1]
				i += 4
			}

			pixOffset += nrgba.Stride

		case cbTC8:
			if d.useTransparent {
				pix, i, j := nrgba.Pix, pixOffset, 0
				tr, tg, tb := d.transparent[1], d.transparent[3], d.transparent[5]

				for x := 0; x < width; x++ {
					r := cdat[j+0]
					g := cdat[j+1]
					b := cdat[j+2]
					a := uint8(0xff)

					if r == tr && g == tg && b == tb {
						a = 0x00
					}

					pix[i+0] = r
					pix[i+1] = g
					pix[i+2] = b
					pix[i+3] = a
					i += 4
					j += 3
				}

				pixOffset += nrgba.Stride
			} else {
				// Expand RGB (3 bytes) to RGBA (4 bytes, alpha 0xFF).
				simd.ExpandRGBToRGBA(rgba.Pix[pixOffset:], cdat, width)

				pixOffset += rgba.Stride
			}

		case cbP1:
			pix, i := paletted.Pix, pixOffset

			for x := 0; x < width; x += 8 {
				b := cdat[x/8]
				for x2 := 0; x2 < 8 && x+x2 < width; x2++ {
					idx := b >> 7
					if len(paletted.Palette) <= int(idx) {
						paletted.Palette = paletted.Palette[:int(idx)+1]
					}

					pix[i] = idx
					i++
					b <<= 1
				}
			}

			pixOffset += paletted.Stride

		case cbP2:
			pix, i := paletted.Pix, pixOffset

			for x := 0; x < width; x += 4 {
				b := cdat[x/4]
				for x2 := 0; x2 < 4 && x+x2 < width; x2++ {
					idx := b >> 6
					if len(paletted.Palette) <= int(idx) {
						paletted.Palette = paletted.Palette[:int(idx)+1]
					}

					pix[i] = idx
					i++
					b <<= 2
				}
			}

			pixOffset += paletted.Stride

		case cbP4:
			pix, i := paletted.Pix, pixOffset

			for x := 0; x < width; x += 2 {
				b := cdat[x/2]
				for x2 := 0; x2 < 2 && x+x2 < width; x2++ {
					idx := b >> 4
					if len(paletted.Palette) <= int(idx) {
						paletted.Palette = paletted.Palette[:int(idx)+1]
					}

					pix[i] = idx
					i++
					b <<= 4
				}
			}

			pixOffset += paletted.Stride

		case cbP8:
			if len(paletted.Palette) != 256 {
				for x := 0; x < width; x++ {
					if len(paletted.Palette) <= int(cdat[x]) {
						paletted.Palette = paletted.Palette[:int(cdat[x])+1]
					}
				}
			}

			copy(paletted.Pix[pixOffset:], cdat)

			pixOffset += paletted.Stride

		case cbTCA8:
			copy(nrgba.Pix[pixOffset:], cdat)

			pixOffset += nrgba.Stride

		case cbG16:
			if d.useTransparent {
				ty := uint16(d.transparent[0])<<8 | uint16(d.transparent[1])
				pix, i := nrgba64.Pix, pixOffset

				for x := 0; x < width; x++ {
					yhi, ylo := cdat[2*x+0], cdat[2*x+1]
					ahi, alo := uint8(0xff), uint8(0xff)

					if uint16(yhi)<<8|uint16(ylo) == ty {
						ahi, alo = 0x00, 0x00
					}

					pix[i+0], pix[i+1] = yhi, ylo
					pix[i+2], pix[i+3] = yhi, ylo
					pix[i+4], pix[i+5] = yhi, ylo
					pix[i+6], pix[i+7] = ahi, alo
					i += 8
				}

				pixOffset += nrgba64.Stride
			} else {
				// image.Gray16.Pix is big-endian Y, exactly the decoded byte order.
				copy(gray16.Pix[pixOffset:], cdat)

				pixOffset += gray16.Stride
			}

		case cbGA16:
			// Expand gray+alpha (4 bytes) to NRGBA64 (8 bytes) with direct Pix writes,
			// avoiding the per-pixel SetNRGBA64 call and bounds checks.
			pix, j := nrgba64.Pix, pixOffset

			for x := 0; x < width; x++ {
				yhi, ylo := cdat[4*x+0], cdat[4*x+1]
				pix[j+0], pix[j+1] = yhi, ylo
				pix[j+2], pix[j+3] = yhi, ylo
				pix[j+4], pix[j+5] = yhi, ylo
				pix[j+6], pix[j+7] = cdat[4*x+2], cdat[4*x+3]
				j += 8
			}

			pixOffset += nrgba64.Stride

		case cbTC16:
			if d.useTransparent {
				tr := uint16(d.transparent[0])<<8 | uint16(d.transparent[1])
				tg := uint16(d.transparent[2])<<8 | uint16(d.transparent[3])
				tb := uint16(d.transparent[4])<<8 | uint16(d.transparent[5])
				pix, i := nrgba64.Pix, pixOffset

				for x := 0; x < width; x++ {
					rhi, rlo := cdat[6*x+0], cdat[6*x+1]
					ghi, glo := cdat[6*x+2], cdat[6*x+3]
					bhi, blo := cdat[6*x+4], cdat[6*x+5]
					ahi, alo := uint8(0xff), uint8(0xff)

					if uint16(rhi)<<8|uint16(rlo) == tr &&
						uint16(ghi)<<8|uint16(glo) == tg &&
						uint16(bhi)<<8|uint16(blo) == tb {
						ahi, alo = 0x00, 0x00
					}

					pix[i+0], pix[i+1] = rhi, rlo
					pix[i+2], pix[i+3] = ghi, glo
					pix[i+4], pix[i+5] = bhi, blo
					pix[i+6], pix[i+7] = ahi, alo
					i += 8
				}

				pixOffset += nrgba64.Stride
			} else {
				// image.RGBA64.Pix is big-endian RGBA; the decoded RGB byte order matches,
				// so copy the 6 colour bytes and set alpha to 0xffff.
				pix, i := rgba64.Pix, pixOffset
				for x := 0; x < width; x++ {
					pix[i+0], pix[i+1] = cdat[6*x+0], cdat[6*x+1]
					pix[i+2], pix[i+3] = cdat[6*x+2], cdat[6*x+3]
					pix[i+4], pix[i+5] = cdat[6*x+4], cdat[6*x+5]
					pix[i+6], pix[i+7] = 0xff, 0xff
					i += 8
				}

				pixOffset += rgba64.Stride
			}

		case cbTCA16:
			// image.NRGBA64.Pix is big-endian RGBA, exactly the decoded byte order.
			copy(nrgba64.Pix[pixOffset:], cdat)

			pixOffset += nrgba64.Stride
		}

		// The current row for y is the previous row for y+1.
		pr, cr = cr, pr
	}

	return img, nil
}

// mergePassInto merges a single pass into a full sized image.
func (d *decoder) mergePassInto(dst image.Image, src image.Image, pass int) {
	p := interlacing[pass]

	var (
		srcPix        []uint8
		dstPix        []uint8
		stride        int
		rect          image.Rectangle
		bytesPerPixel int
	)

	switch target := dst.(type) {
	case *image.Alpha:
		srcPix = src.(*image.Alpha).Pix
		dstPix, stride, rect = target.Pix, target.Stride, target.Rect
		bytesPerPixel = 1

	case *image.Alpha16:
		srcPix = src.(*image.Alpha16).Pix
		dstPix, stride, rect = target.Pix, target.Stride, target.Rect
		bytesPerPixel = 2

	case *image.Gray:
		srcPix = src.(*image.Gray).Pix
		dstPix, stride, rect = target.Pix, target.Stride, target.Rect
		bytesPerPixel = 1

	case *image.Gray16:
		srcPix = src.(*image.Gray16).Pix
		dstPix, stride, rect = target.Pix, target.Stride, target.Rect
		bytesPerPixel = 2

	case *image.NRGBA:
		srcPix = src.(*image.NRGBA).Pix
		dstPix, stride, rect = target.Pix, target.Stride, target.Rect
		bytesPerPixel = 4

	case *image.NRGBA64:
		srcPix = src.(*image.NRGBA64).Pix
		dstPix, stride, rect = target.Pix, target.Stride, target.Rect
		bytesPerPixel = 8

	case *image.Paletted:
		source := src.(*image.Paletted)
		srcPix = source.Pix
		dstPix, stride, rect = target.Pix, target.Stride, target.Rect
		bytesPerPixel = 1

		if len(target.Palette) < len(source.Palette) {
			// readImagePass can return a paletted image whose implicit palette length
			// (one more than the maximum Pix value) is larger than the explicit palette length
			// (what's in the PLTE chunk). Make the same adjustment here.
			target.Palette = source.Palette
		}

	case *image.RGBA:
		srcPix = src.(*image.RGBA).Pix
		dstPix, stride, rect = target.Pix, target.Stride, target.Rect
		bytesPerPixel = 4

	case *image.RGBA64:
		srcPix = src.(*image.RGBA64).Pix
		dstPix, stride, rect = target.Pix, target.Stride, target.Rect
		bytesPerPixel = 8
	}

	s, bounds := 0, src.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		dBase := (y*p.yFactor+p.yOffset-rect.Min.Y)*stride + (p.xOffset-rect.Min.X)*bytesPerPixel
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			d := dBase + x*p.xFactor*bytesPerPixel
			copy(dstPix[d:], srcPix[s:s+bytesPerPixel])

			s += bytesPerPixel
		}
	}
}

// parseIDAT decodes the image data and verifies the IDAT chunk checksum.
func (d *decoder) parseIDAT(length uint32) (err error) {
	d.idatLength = length

	d.img, err = d.decode()
	if err != nil {
		return err
	}

	return d.verifyChecksum()
}

// parseIEND validates the IEND chunk length and checksum.
func (d *decoder) parseIEND(length uint32) error {
	if length != 0 {
		return FormatError("bad IEND length")
	}

	return d.verifyChecksum()
}

// parseChunk reads and dispatches a chunk according to the current decoder stage.
func (d *decoder) parseChunk(configOnly bool) error {
	// Read the length and chunk type.
	if _, err := io.ReadFull(d.r, d.tmp[:8]); err != nil {
		return err
	}

	length := binary.BigEndian.Uint32(d.tmp[:4])
	d.crc.Reset()

	if _, err := d.crc.Write(d.tmp[4:8]); err != nil {
		return err
	}

	// Read the chunk data.
	switch string(d.tmp[4:8]) {
	case "IHDR":
		if d.stage != dsStart {
			return chunkOrderError
		}

		d.stage = dsSeenIHDR

		return d.parseIHDR(length)

	case "PLTE":
		if d.stage != dsSeenIHDR {
			return chunkOrderError
		}

		d.stage = dsSeenPLTE

		return d.parsePLTE(length)

	case "tRNS":
		if cbPaletted(d.cb) {
			if d.stage != dsSeenPLTE {
				return chunkOrderError
			}
		} else if cbTrueColor(d.cb) {
			if d.stage != dsSeenIHDR && d.stage != dsSeenPLTE {
				return chunkOrderError
			}
		} else if d.stage != dsSeenIHDR {
			return chunkOrderError
		}

		d.stage = dsSeentRNS

		return d.parsetRNS(length)

	case "IDAT":
		if d.stage < dsSeenIHDR || d.stage > dsSeenIDAT || (d.stage == dsSeenIHDR && cbPaletted(d.cb)) {
			return chunkOrderError
		} else if d.stage == dsSeenIDAT {
			// Ignore trailing zero-length or garbage IDAT chunks.
			//
			// This does not affect valid PNG images that contain multiple IDAT chunks,
			// since the first call to parseIDAT below
			// will consume all consecutive IDAT chunks required for decoding the image.
			break
		}

		d.stage = dsSeenIDAT

		if configOnly {
			return nil
		}

		return d.parseIDAT(length)

	case "IEND":
		if d.stage != dsSeenIDAT {
			return chunkOrderError
		}

		d.stage = dsSeenIEND

		return d.parseIEND(length)
	}

	if length > 0x7fffffff {
		return FormatError(fmt.Sprintf("Bad chunk length: %d", length))
	}

	// Ignore this chunk (of a known length).
	var ignored [4096]byte

	for length > 0 {
		readLength := min(length, uint32(len(ignored)))

		_, err := io.ReadFull(d.r, ignored[:readLength])
		if err != nil {
			return err
		}

		if _, err := d.crc.Write(ignored[:readLength]); err != nil {
			return err
		}

		length -= readLength
	}

	return d.verifyChecksum()
}

// verifyChecksum compares the stored checksum with the accumulated chunk CRC.
func (d *decoder) verifyChecksum() error {
	if _, err := io.ReadFull(d.r, d.tmp[:4]); err != nil {
		return err
	}

	if binary.BigEndian.Uint32(d.tmp[:4]) != d.crc.Sum32() {
		return FormatError("invalid checksum")
	}

	return nil
}

// checkHeader reads and validates the PNG signature.
func (d *decoder) checkHeader() error {
	_, err := io.ReadFull(d.r, d.tmp[:len(pngHeader)])
	if err != nil {
		return err
	}

	if string(d.tmp[:len(pngHeader)]) != pngHeader {
		return FormatError("not a PNG file")
	}

	return nil
}

// Decode reads a PNG image from r and returns it as an [image.Image].
// The type of Image returned depends on the PNG contents.
func Decode(r io.Reader) (image.Image, error) {
	var dec Decoder

	return dec.Decode(r)
}

// Decode reads a PNG image from r and returns it as an [image.Image].
// If d.BufferPool is non-nil, it may be used to reduce allocations when decoding.
func (d *Decoder) Decode(r io.Reader) (image.Image, error) {
	dec := &decoder{
		r:          r,
		crc:        crc32.NewIEEE(),
		bufferPool: d.BufferPool,
	}
	if err := dec.checkHeader(); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}

		return nil, err
	}

	for dec.stage != dsSeenIEND {
		if err := dec.parseChunk(false); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}

			return nil, err
		}
	}

	return dec.img, nil
}

// DecodeConfig returns the color model and dimensions of a PNG image without
// decoding the entire image.
func DecodeConfig(r io.Reader) (image.Config, error) {
	d := &decoder{
		r:   r,
		crc: crc32.NewIEEE(),
	}
	if err := d.checkHeader(); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}

		return image.Config{}, err
	}

	for {
		if err := d.parseChunk(true); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}

			return image.Config{}, err
		}

		if cbPaletted(d.cb) {
			if d.stage >= dsSeentRNS {
				break
			}
		} else {
			if d.stage >= dsSeenIHDR {
				break
			}
		}
	}

	var cm color.Model

	switch d.cb {
	case cbG1, cbG2, cbG4, cbG8:
		cm = color.GrayModel

	case cbGA8:
		cm = color.NRGBAModel

	case cbTC8:
		cm = color.RGBAModel

	case cbP1, cbP2, cbP4, cbP8:
		cm = d.palette

	case cbTCA8:
		cm = color.NRGBAModel

	case cbG16:
		cm = color.Gray16Model

	case cbGA16:
		cm = color.NRGBA64Model

	case cbTC16:
		cm = color.RGBA64Model

	case cbTCA16:
		cm = color.NRGBA64Model
	}

	return image.Config{
		ColorModel: cm,
		Width:      d.width,
		Height:     d.height,
	}, nil
}

// init registers the PNG format with the image package.
func init() {
	image.RegisterFormat("png", pngHeader, Decode, DecodeConfig)
}

// cbPaletted reports whether cb encodes indexed-color data.
func cbPaletted(cb int) bool {
	return cbP1 <= cb && cb <= cbP8
}

// cbTrueColor reports whether cb encodes true-color data without alpha.
func cbTrueColor(cb int) bool {
	return cb == cbTC8 || cb == cbTC16
}
