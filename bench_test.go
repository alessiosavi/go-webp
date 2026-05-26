// Copyright 2014 <chaishushan{AT}gmail.com>. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package webp

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"testing"
)

func BenchmarkGetInfo(b *testing.B) {
	data, err := os.ReadFile("./testdata/1_webp_ll.webp")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		GetInfo(data)
	}
	b.StopTimer()
}

func BenchmarkDecodeGray(b *testing.B) {
	data, err := os.ReadFile("./testdata/1_webp_ll.webp")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m, err := DecodeGray(data)
		if err != nil {
			b.Fatal(err)
		}
		_ = m
	}
	b.StopTimer()
}

func BenchmarkDecodeRGB(b *testing.B) {
	data, err := os.ReadFile("./testdata/1_webp_ll.webp")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m, err := DecodeRGB(data)
		if err != nil {
			b.Fatal(err)
		}
		_ = m
	}
	b.StopTimer()
}

func BenchmarkDecodeRGBA(b *testing.B) {
	data, err := os.ReadFile("./testdata/1_webp_ll.webp")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m, err := DecodeRGBA(data)
		if err != nil {
			b.Fatal(err)
		}
		_ = m
	}
	b.StopTimer()
}

func BenchmarkDecodeGrayToSize(b *testing.B) {
	data, err := os.ReadFile("./testdata/1_webp_ll.webp")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m, err := DecodeGrayToSize(data, 32, 32)
		if err != nil {
			b.Fatal(err)
		}
		_ = m
	}
	b.StopTimer()
}

func BenchmarkDecodeRGBToSize(b *testing.B) {
	data, err := os.ReadFile("./testdata/1_webp_ll.webp")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m, err := DecodeRGBToSize(data, 32, 32)
		if err != nil {
			b.Fatal(err)
		}
		_ = m
	}
	b.StopTimer()
}

func BenchmarkDecodeRGBAToSize(b *testing.B) {
	data, err := os.ReadFile("./testdata/1_webp_ll.webp")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m, err := DecodeRGBAToSize(data, 32, 32)
		if err != nil {
			b.Fatal(err)
		}
		_ = m
	}
	b.StopTimer()
}

func BenchmarkEncodeAndDecode(b *testing.B) {
	var buf bytes.Buffer

	img, err := loadImage("1_webp_ll.png")
	if err != nil {
		b.Fatal(err)
	}
	s := img.Bounds().Size()
	b.SetBytes(int64(s.X * s.Y * 4))

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err = Encode(&buf, img, nil); err != nil {
			b.Fatal(err)
		}
		if _, err = Decode(&buf); err != nil {
			b.Fatal(err)
		}
	}
}

func benchEncodeFrom(b *testing.B, src image.Image, opt *Options) {
	b.Helper()
	var buf bytes.Buffer
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		if err := Encode(&buf, src, opt); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEncodeRGBA_FromNRGBA(b *testing.B) {
	m := toNRGBA(loadBenchPNG(b, "testdata/video-001.png"))
	benchEncodeFrom(b, m, &Options{Quality: 90})
}

func BenchmarkEncodeRGB_FromYCbCr(b *testing.B) {
	m := loadBenchPNG(b, "testdata/video-001.png")
	yc := toYCbCr(m)
	benchEncodeFrom(b, yc, &Options{Quality: 90})
}

func BenchmarkDecodeRGBAInto(b *testing.B) {
	data, err := os.ReadFile("testdata/photo.lossy.webp")
	if err != nil {
		b.Fatal(err)
	}
	w, h, _, err := GetInfo(data)
	if err != nil {
		b.Fatal(err)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := DecodeRGBAInto(data, dst); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecodeRGBALarge(b *testing.B) {
	data, err := os.ReadFile("testdata/photo.lossy.webp")
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := DecodeRGBA(data); err != nil {
			b.Fatal(err)
		}
	}
}

func loadBenchPNG(b *testing.B, name string) image.Image {
	b.Helper()
	f, err := os.Open(name)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	m, err := png.Decode(f)
	if err != nil {
		b.Fatal(err)
	}
	return m
}

func toYCbCr(m image.Image) *image.YCbCr {
	b := m.Bounds()
	yc := image.NewYCbCr(b, image.YCbCrSubsampleRatio420)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bb, _ := m.At(x, y).RGBA()
			yy, cb, cr := color.RGBToYCbCr(uint8(r>>8), uint8(g>>8), uint8(bb>>8))
			yc.Y[yc.YOffset(x, y)] = yy
			yc.Cb[yc.COffset(x, y)] = cb
			yc.Cr[yc.COffset(x, y)] = cr
		}
	}
	return yc
}

func toNRGBA(m image.Image) *image.NRGBA {
	b := m.Bounds()
	dst := image.NewNRGBA(b)
	draw.Draw(dst, b, m, b.Min, draw.Src)
	return dst
}
