package chat

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// previewSize is the longest side of a preview: a thumbnail's worth of image,
// small enough to load along with the chat it belongs to.
const previewSize = 256

// Image is the content of an image as the API serves it: the media type the
// image's data URL declares, and the image's bytes, either the image itself or a
// preview of it.
type Image struct {
	ContentType string
	Data        []byte
}

// imageData reads an image's data URL into the content to serve it as, taking a
// preview of the image rather than the image itself when asked for one.
func imageData(dataURL string, preview bool) (*Image, error) {
	contentType, data, err := splitDataURL(dataURL)
	if err != nil {
		return nil, err
	}
	if !preview {
		return &Image{ContentType: contentType, Data: data}, nil
	}
	return previewImage(contentType, data)
}

// previewImage scales an image down so that neither of its sides exceeds
// previewSize, and returns it as a PNG: re-encoding keeps a preview small
// whatever the image was. An image already small enough is returned as it is.
func previewImage(contentType string, data []byte) (*Image, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}

	bounds := img.Bounds()
	if bounds.Dx() <= previewSize && bounds.Dy() <= previewSize {
		return &Image{ContentType: contentType, Data: data}, nil
	}

	scale := math.Min(float64(previewSize)/float64(bounds.Dx()), float64(previewSize)/float64(bounds.Dy()))
	preview := image.NewRGBA(image.Rect(0, 0, max(int(float64(bounds.Dx())*scale), 1), max(int(float64(bounds.Dy())*scale), 1)))
	draw.CatmullRom.Scale(preview, preview.Bounds(), img, bounds, draw.Over, nil)

	var encoded bytes.Buffer
	if err := png.Encode(&encoded, preview); err != nil {
		return nil, fmt.Errorf("encode preview: %w", err)
	}
	return &Image{ContentType: "image/png", Data: encoded.Bytes()}, nil
}

// splitDataURL splits a data URL into the media type it declares and the bytes
// it carries.
func splitDataURL(dataURL string) (contentType string, data []byte, err error) {
	rest, ok := strings.CutPrefix(dataURL, "data:")
	if !ok {
		return "", nil, fmt.Errorf("image is not a data URL")
	}
	header, payload, ok := strings.Cut(rest, ",")
	if !ok {
		return "", nil, fmt.Errorf("malformed data URL")
	}
	contentType, encoded := strings.CutSuffix(header, ";base64")
	if !encoded {
		return contentType, []byte(payload), nil
	}
	data, err = base64.StdEncoding.DecodeString(payload)
	return contentType, data, err
}
