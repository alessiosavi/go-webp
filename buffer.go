// Copyright 2026. Opt-in zero-allocation decode API.
package webp

import (
	"errors"
	"image"
)

// DecodeRGBAInto decodes a WebP image directly into dst, which the caller owns
// and may reuse across calls for allocation-free decoding. dst.Rect must equal
// the WebP image dimensions and dst.Stride must be 4*width.
func DecodeRGBAInto(data []byte, dst *image.RGBA) error {
	if dst == nil {
		return errors.New("webp: DecodeRGBAInto, dst is nil")
	}
	w, h, _, err := webpGetInfo(data)
	if err != nil {
		return err
	}
	if dst.Rect.Dx() != w || dst.Rect.Dy() != h {
		return errors.New("webp: DecodeRGBAInto, dst size does not match image")
	}
	if dst.Stride != 4*w || len(dst.Pix) < 4*w*h {
		return errors.New("webp: DecodeRGBAInto, dst buffer too small")
	}
	return webpDecodeInto(data, dst.Pix, w, h, 4)
}

// DecodeRGBInto decodes a WebP image directly into dst (see DecodeRGBAInto).
func DecodeRGBInto(data []byte, dst *RGBImage) error {
	if dst == nil {
		return errors.New("webp: DecodeRGBInto, dst is nil")
	}
	w, h, _, err := webpGetInfo(data)
	if err != nil {
		return err
	}
	if dst.XRect.Dx() != w || dst.XRect.Dy() != h {
		return errors.New("webp: DecodeRGBInto, dst size does not match image")
	}
	if dst.XStride != 3*w || len(dst.XPix) < 3*w*h {
		return errors.New("webp: DecodeRGBInto, dst buffer too small")
	}
	return webpDecodeInto(data, dst.XPix, w, h, 3)
}

// DecodeGrayInto decodes a WebP image directly into dst (see DecodeRGBAInto).
func DecodeGrayInto(data []byte, dst *image.Gray) error {
	if dst == nil {
		return errors.New("webp: DecodeGrayInto, dst is nil")
	}
	w, h, _, err := webpGetInfo(data)
	if err != nil {
		return err
	}
	if dst.Rect.Dx() != w || dst.Rect.Dy() != h {
		return errors.New("webp: DecodeGrayInto, dst size does not match image")
	}
	if dst.Stride != w || len(dst.Pix) < w*h {
		return errors.New("webp: DecodeGrayInto, dst buffer too small")
	}
	return webpDecodeInto(data, dst.Pix, w, h, 1)
}
