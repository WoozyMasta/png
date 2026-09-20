// Copyright 2016 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package png_test

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"log"
	"os"

	"github.com/woozymasta/png"
)

// ExampleDecode decodes a PNG image and prints a grayscale preview.
func ExampleDecode() {
	// This example uses png.Decode which can only decode PNG images.
	// Consider using the general image.Decode as it can sniff and decode any registered image format.
	data, err := os.ReadFile("testdata/gopher.png")
	if err != nil {
		log.Fatal(err)
	}

	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		log.Fatal(err)
	}

	const previewSize = 8

	bounds := img.Bounds()
	levels := []string{" ", "░", "▒", "▓", "█"}

	fmt.Printf("%dx%d grayscale preview:\n", previewSize, previewSize)

	for y := range previewSize {
		py := bounds.Min.Y + y*bounds.Dy()/previewSize

		fmt.Print("|")

		for x := range previewSize {
			px := bounds.Min.X + x*bounds.Dx()/previewSize
			c := color.GrayModel.Convert(img.At(px, py)).(color.Gray)
			level := c.Y / 51 // 51 * 5 = 255

			if level == 5 {
				level--
			}

			fmt.Print(levels[level])
		}

		fmt.Println("|")
	}

	// Output:
	// 8x8 grayscale preview:
	// |    ░   |
	// |  ▒▓█▓  |
	// | ▓█▒▒▓▓ |
	// |  ▓▓▓▓▓▒|
	// |  ▓▓▓▒▓▓|
	// |   ▓▓▓▓▓|
	// |   ▓▓▓▓░|
	// |   ▓▓▓  |
}

// ExampleEncode generates an NRGBA image and encodes it as PNG data.
func ExampleEncode() {
	const width, height = 256, 256

	// Create a colored image of the given width and height.
	img := image.NewNRGBA(image.Rect(0, 0, width, height))

	for y := range height {
		for x := range width {
			img.Set(x, y, color.NRGBA{
				R: uint8((x + y) & 255),
				G: uint8((x + y) << 1 & 255),
				B: uint8((x + y) << 2 & 255),
				A: 255,
			})
		}
	}

	var encoded bytes.Buffer

	if err := png.Encode(&encoded, img); err != nil {
		log.Fatal(err)
	}

	fmt.Println("encoded PNG")

	// Output:
	// encoded PNG
}
