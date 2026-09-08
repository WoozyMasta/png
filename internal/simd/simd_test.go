package simd

import (
	"bytes"
	"math/rand"
	"testing"
)

// testLengths includes sub-block (<16), exact multiples, and just-over
// multiples so the vector body and the scalar tail are both exercised.
var testLengths = []int{0, 1, 7, 15, 16, 17, 31, 32, 33, 48, 63, 64, 255, 256, 257, 1000}

// pixelCounts spans below the SIMD threshold (<6 px => fully scalar), exact
// 4-pixel group boundaries, and odd remainders that exercise the scalar tail.
var pixelCounts = []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 15, 16, 17, 63, 64, 65, 640}

// TestAddInto compares the byte-add kernel with a scalar reference.
func TestAddInto(t *testing.T) {
	//nolint:gosec // G404: deterministic test inputs are required.
	r := rand.New(rand.NewSource(1))
	for _, n := range testLengths {
		dst := randBytes(n, r)
		src := randBytes(n, r)

		got := append([]byte(nil), dst...)
		want := append([]byte(nil), dst...)

		AddInto(got, src)

		for i := range n {
			want[i] += src[i]
		}

		if !bytes.Equal(got, want) {
			t.Fatalf("AddInto n=%d:\n got %x\nwant %x", n, got, want)
		}
	}
}

// TestSubAndSumAbs compares byte differences and their signed-byte magnitude sum.
func TestSubAndSumAbs(t *testing.T) {
	//nolint:gosec // G404: deterministic test inputs are required.
	r := rand.New(rand.NewSource(2))
	for _, n := range testLengths {
		a := randBytes(n, r)
		b := randBytes(n, r)
		gotDst := make([]byte, n)
		wantDst := make([]byte, n)
		wantSum := 0

		for i := range n {
			d := a[i] - b[i]
			wantDst[i] = d
			wantSum += refAbs8(d)
		}

		gotSum := SubAndSumAbs(gotDst, a, b)
		if gotSum != wantSum || !bytes.Equal(gotDst, wantDst) {
			t.Fatalf("SubAndSumAbs n=%d: sum got %d want %d\n dst got %x\n    want %x",
				n, gotSum, wantSum, gotDst, wantDst)
		}
	}
}

// TestExpandRGBToRGBA verifies RGB expansion and opaque alpha bytes.
func TestExpandRGBToRGBA(t *testing.T) {
	//nolint:gosec // G404: deterministic test inputs are required.
	r := rand.New(rand.NewSource(4))
	for _, px := range pixelCounts {
		src := randBytes(px*3, r)
		got := make([]byte, px*4)
		want := make([]byte, px*4)
		ExpandRGBToRGBA(got, src, px)

		for i := range px {
			want[4*i+0] = src[3*i+0]
			want[4*i+1] = src[3*i+1]
			want[4*i+2] = src[3*i+2]
			want[4*i+3] = 0xff
		}

		if !bytes.Equal(got, want) {
			t.Fatalf("ExpandRGBToRGBA px=%d:\n got %x\nwant %x", px, got, want)
		}
	}
}

// TestCompactRGBAToRGB verifies RGBA compaction without writing past the output.
func TestCompactRGBAToRGB(t *testing.T) {
	//nolint:gosec // G404: deterministic test inputs are required.
	r := rand.New(rand.NewSource(5))
	for _, px := range pixelCounts {
		src := randBytes(px*4, r)
		// Pre-fill dst with a sentinel to catch stray writes past 3*npix.
		got := bytes.Repeat([]byte{0xAB}, px*3)
		want := bytes.Repeat([]byte{0xAB}, px*3)
		CompactRGBAToRGB(got, src, px)

		for i := range px {
			want[3*i+0] = src[4*i+0]
			want[3*i+1] = src[4*i+1]
			want[3*i+2] = src[4*i+2]
		}

		if !bytes.Equal(got, want) {
			t.Fatalf("CompactRGBAToRGB px=%d:\n got %x\nwant %x", px, got, want)
		}
	}
}

// randBytes returns n pseudo-random bytes from r.
func randBytes(n int, r *rand.Rand) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Intn(256) & 0xff)
	}

	return b
}

// refAbs8 is the PNG spec definition, kept independent of the kernels
// so the test does not validate the implementation against itself.
func refAbs8(d byte) int {
	if d < 128 {
		return int(d)
	}

	return 256 - int(d)
}
