package provider

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"math"
)

// Image contains the normalized input, independent of the original file.
type Image struct {
	MIME   string `json:"mime"`
	Data   []byte `json:"data"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

func NormalizeImage(data []byte) (Image, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Image{}, err
	}
	w, h := cfg.Width, cfg.Height
	if w < 1 || h < 1 || w > 64000000/h {
		return Image{}, fmt.Errorf("image dimensions exceed decode limit")
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return Image{}, err
	}
	const maxBytes = 5 << 20
	if w <= 2000 && h <= 2000 && base64.StdEncoding.EncodedLen(len(data)) <= maxBytes {
		return Image{"image/" + format, data, w, h}, nil
	}
	scale := math.Min(1, 2000/float64(max(w, h)))
	for {
		nw, nh := max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		for y := 0; y < nh; y++ {
			for x := 0; x < nw; x++ {
				dst.Set(x, y, src.At(src.Bounds().Min.X+x*w/nw, src.Bounds().Min.Y+y*h/nh))
			}
		}
		var out bytes.Buffer
		if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85}); err != nil {
			return Image{}, err
		}
		if base64.StdEncoding.EncodedLen(out.Len()) <= maxBytes {
			return Image{"image/jpeg", out.Bytes(), nw, nh}, nil
		}
		scale *= 0.75
	}
}

// ImageTokens estimates the cost of image input in 512-pixel tiles.
func (m Message) ImageTokens() int {
	total := 0
	for _, im := range m.Images {
		total += 85 + 170*((im.Width+511)/512)*((im.Height+511)/512)
	}
	return total
}
