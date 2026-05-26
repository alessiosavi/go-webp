// Copyright 2026. Golden tests: optimization phases must not change output.
package webp

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

// Decode output MUST stay byte-identical across every phase, including the
// libwebp upgrade. Encode output stays byte-identical within a libwebp version;
// the libwebp 1.6.0 upgrade regenerates encodeGoldenFile (see plan Task 4).
const (
	decodeGoldenFile = "testdata/golden/decode_sha256.json"
	encodeGoldenFile = "testdata/golden/encode_sha256.json"
)

var goldenWebP = []string{
	"testdata/1_webp_ll.webp", "testdata/2_webp_ll.webp",
	"testdata/3_webp_ll.webp", "testdata/4_webp_ll.webp",
	"testdata/5_webp_ll.webp", "testdata/1_webp_a.webp",
	"testdata/photo.lossy.webp",
}

var goldenPNG = []string{
	"testdata/1_webp_ll.png", "testdata/2_webp_ll.png",
	"testdata/3_webp_ll.png", "testdata/4_webp_ll.png",
	"testdata/5_webp_ll.png", "testdata/video-001.png",
}

func sha256hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func loadGolden(t *testing.T, path string) map[string]string {
	t.Helper()
	m := map[string]string{}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return m
	}
	if err != nil {
		t.Fatalf("loadGolden %s: %v", path, err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("loadGolden %s: %v", path, err)
	}
	return m
}

func writeGolden(t *testing.T, path string, m map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(m, "", "  ") // json sorts map keys
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func loadPNG(t *testing.T, name string) image.Image {
	t.Helper()
	f, err := os.Open(name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	defer f.Close()
	m, err := png.Decode(f)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return m
}

func checkGolden(t *testing.T, file string, got map[string]string) {
	t.Helper()
	if os.Getenv("WEBP_GOLDEN_UPDATE") != "" {
		writeGolden(t, file, got)
		t.Logf("updated %s (%d entries)", file, len(got))
		return
	}
	want := loadGolden(t, file)
	if len(want) == 0 {
		t.Fatalf("%s empty; run `WEBP_GOLDEN_UPDATE=1 go test -run Golden`", file)
	}
	for k, g := range got {
		w, ok := want[k]
		if !ok {
			t.Errorf("%s: %q missing from golden", file, k)
		} else if g != w {
			t.Errorf("%s: %q output changed\n got %s\nwant %s", file, k, g, w)
		}
	}
	for k := range want {
		if _, ok := got[k]; !ok {
			t.Errorf("%s: %q present in golden but no longer tested", file, k)
		}
	}
}

func TestGoldenDecodeRGBA(t *testing.T) {
	got := map[string]string{}
	for _, name := range goldenWebP {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		m, err := DecodeRGBA(data)
		if err != nil {
			t.Errorf("%s: DecodeRGBA: %v", name, err)
			continue
		}
		got[name] = sha256hex(m.Pix)
	}
	checkGolden(t, decodeGoldenFile, got)
}

func TestGoldenDecodeRGB(t *testing.T) {
	got := make(map[string]string, len(goldenWebP))
	for _, name := range goldenWebP {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		img, err := DecodeRGB(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got[name] = sha256hex(img.XPix)
	}
	checkGolden(t, "testdata/golden/decode_rgb_sha256.json", got)
}

func TestGoldenDecodeGray(t *testing.T) {
	got := make(map[string]string, len(goldenWebP))
	for _, name := range goldenWebP {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		img, err := DecodeGray(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got[name] = sha256hex(img.Pix)
	}
	checkGolden(t, "testdata/golden/decode_gray_sha256.json", got)
}

func TestGoldenEncode(t *testing.T) {
	cases := []struct {
		tag string
		opt *Options
	}{
		{"lossy_q90", &Options{Quality: 90}},
		{"lossless", &Options{Lossless: true}},
	}
	got := map[string]string{}
	for _, name := range goldenPNG {
		m := loadPNG(t, name)
		for _, c := range cases {
			var buf bytes.Buffer
			if err := Encode(&buf, m, c.opt); err != nil {
				t.Fatalf("%s/%s: %v", name, c.tag, err)
			}
			got[name+"#"+c.tag] = sha256hex(buf.Bytes())
		}
	}
	checkGolden(t, encodeGoldenFile, got)
}

func TestDecodeRGBAInto(t *testing.T) {
	data, err := os.ReadFile("testdata/1_webp_ll.webp")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := DecodeRGBA(data)
	if err != nil {
		t.Fatal(err)
	}
	dst := image.NewRGBA(ref.Bounds())
	if err := DecodeRGBAInto(data, dst); err != nil {
		t.Fatal(err)
	}
	if sha256hex(dst.Pix) != sha256hex(ref.Pix) {
		t.Error("DecodeRGBAInto produced different pixels than DecodeRGBA")
	}
	// wrong-size destination must error, not corrupt memory
	small := image.NewRGBA(image.Rect(0, 0, 1, 1))
	if err := DecodeRGBAInto(data, small); err == nil {
		t.Error("expected error for mismatched destination size")
	}
}

// TestEncodeRoundTrip is version-independent: it survives the libwebp upgrade.
// Exact lossless preserves every byte (including RGB under alpha=0), so the
// decoded pixels must equal the encoder input exactly.
func TestEncodeRoundTrip(t *testing.T) {
	for _, name := range goldenPNG {
		src := toRGBAImage(loadPNG(t, name))
		var buf bytes.Buffer
		if err := Encode(&buf, src, &Options{Lossless: true, Exact: true}); err != nil {
			t.Fatalf("%s: encode: %v", name, err)
		}
		dec, err := DecodeRGBA(buf.Bytes())
		if err != nil {
			t.Fatalf("%s: re-decode: %v", name, err)
		}
		if !bytes.Equal(dec.Pix, src.Pix) {
			t.Errorf("%s: exact-lossless round-trip changed pixels", name)
		}
	}
}
