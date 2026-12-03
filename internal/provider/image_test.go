package provider

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"math/rand"
	"testing"
)

func pngOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestNormalizeImageKeepsSmallImage(t *testing.T) {
	data := pngOf(t, image.NewRGBA(image.Rect(0, 0, 40, 30)))
	im, err := NormalizeImage(data)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(im.Data, data) || im.MIME != "image/png" || im.Width != 40 || im.Height != 30 {
		t.Fatalf("small image changed: %s %dx%d, %d bytes", im.MIME, im.Width, im.Height, len(im.Data))
	}
}

// TestNormalizeImageScalesDown: media.image allows 2000 px a side.
func TestNormalizeImageScalesDown(t *testing.T) {
	data := pngOf(t, image.NewRGBA(image.Rect(0, 0, 4000, 1000)))
	im, err := NormalizeImage(data)
	if err != nil {
		t.Fatal(err)
	}
	if im.Width != 2000 || im.Height != 500 {
		t.Fatalf("scaled to %dx%d, want 2000x500", im.Width, im.Height)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(im.Data))
	if err != nil || cfg.Width != im.Width || cfg.Height != im.Height || im.MIME != "image/jpeg" {
		t.Fatalf("stored bytes are %v %v, MIME %s", cfg, err, im.MIME)
	}
}

// TestNormalizeImageShrinksBytes: media.image allows 5 MiB of base64 text,
// even when the pixel size is within bounds.
func TestNormalizeImageShrinksBytes(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	src := image.NewRGBA(image.Rect(0, 0, 1800, 1800))
	for i := 0; i < len(src.Pix); i += 4 {
		src.Pix[i], src.Pix[i+1], src.Pix[i+2], src.Pix[i+3] = byte(rnd.Intn(256)), byte(rnd.Intn(256)), byte(rnd.Intn(256)), 255
	}
	data := pngOf(t, src)
	if base64.StdEncoding.EncodedLen(len(data)) <= 5<<20 {
		t.Fatalf("test image is only %d bytes", len(data))
	}
	im, err := NormalizeImage(data)
	if err != nil {
		t.Fatal(err)
	}
	if n := base64.StdEncoding.EncodedLen(len(im.Data)); n > 5<<20 {
		t.Fatalf("still %d base64 bytes", n)
	}
	if im.Width > 2000 || im.Height > 2000 || im.Width < 1 {
		t.Fatalf("size %dx%d", im.Width, im.Height)
	}
}

func TestNormalizeImageRejectsGarbage(t *testing.T) {
	if _, err := NormalizeImage([]byte("not an image")); err == nil {
		t.Fatal("garbage accepted")
	}
}

func TestImageTokensInTiles(t *testing.T) {
	m := Message{Images: []Image{{Width: 512, Height: 512}, {Width: 1000, Height: 1000}}}
	// 85 + 170*1*1, then 85 + 170*2*2
	if got, want := m.ImageTokens(), 255+765; got != want {
		t.Fatalf("ImageTokens = %d, want %d", got, want)
	}
	if (Message{}).ImageTokens() != 0 {
		t.Fatal("no images must cost nothing")
	}
}
