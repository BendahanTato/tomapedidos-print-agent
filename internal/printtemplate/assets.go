package printtemplate

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image/color"
	"image/png"
)

func RasterFromPNG(dataBase64 string, widthDots int, heightDots int) ([]byte, error) {
	if widthDots <= 0 || heightDots <= 0 || widthDots%8 != 0 || heightDots%8 != 0 {
		return nil, fmt.Errorf("raster dimensions must be positive multiples of eight")
	}
	raw, err := base64.StdEncoding.DecodeString(dataBase64)
	if err != nil {
		return nil, fmt.Errorf("decode logo: %w", err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("decode logo png: %w", err)
	}
	bounds := img.Bounds()
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		return nil, fmt.Errorf("logo has no pixels")
	}
	widthBytes := widthDots / 8
	data := make([]byte, widthBytes*heightDots)
	for y := 0; y < heightDots; y++ {
		sourceY := bounds.Min.Y + y*bounds.Dy()/heightDots
		for x := 0; x < widthDots; x++ {
			sourceX := bounds.Min.X + x*bounds.Dx()/widthDots
			gray := color.GrayModel.Convert(img.At(sourceX, sourceY)).(color.Gray)
			if gray.Y < 128 {
				data[y*widthBytes+x/8] |= 0x80 >> (x % 8)
			}
		}
	}
	return data, nil
}
