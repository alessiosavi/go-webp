# go-webp Performance Optimization Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make `github.com/chai2010/webp` encode/decode faster and near-allocation-free, upgrade vendored libwebp to 1.6.0 and Go deps, without changing observable behavior or breaking the public API.

**Architecture:** A CGo wrapper compiling vendored libwebp from source. Work proceeds in gated phases: a golden-test safety net is built first, then dependency/libwebp upgrades, then CGo build flags, the encoder rewrite, Go-side conversion fast paths, decode-into-buffer, and a new opt-in zero-alloc API.

**Tech Stack:** Go 1.26, CGo, libwebp 1.6.0 (C), `image/draw`, `unsafe.Slice`.

**Reference spec:** `docs/superpowers/specs/2026-05-21-go-webp-performance-optimization-design.md`

---

## Environment notes

- **Worktree:** execute on an isolated git worktree (created via `superpowers:using-git-worktrees`).
- **Benchmark output is intercepted by a shell wrapper (`rtk`).** Plain `go test ./...`
  reports pass/fail fine, but `go test -bench` output is dropped. Run benchmarks via a
  script file the wrapper does not rewrite:
  ```bash
  printf '#!/bin/bash\ncd %s\nexec go test "$@"\n' "$PWD" > /tmp/gt.sh && chmod +x /tmp/gt.sh
  bash /tmp/gt.sh -run='^$' -bench=. -benchmem -count=10 > /tmp/bench.out 2>&1
  ```
  Then read `/tmp/bench.out` directly.
- **Install tooling once:** `go install golang.org/x/perf/cmd/benchstat@latest`
- `staticcheck` is at `~/go/bin/staticcheck`.

## File Structure

**Created:**
- `golden_test.go` — decode + encode golden tests (behavior lock).
- `testdata/golden/decode_sha256.json`, `testdata/golden/encode_sha256.json` — golden hashes.
- `buffer.go` — new opt-in zero-allocation decode API.
- `internal/libwebp-1.6.0/` — upgraded vendored libwebp (replaces `internal/libwebp-1.4.0/`).

**Modified:**
- `capi.go` — CGo flags, `unsafe.Slice`, decode rewired to decode-into.
- `internal/src/webp.c`, `internal/include/webp.h` — encoder rewrite, decode-into C functions.
- `gen_helper.go` — vendored libwebp path.
- `writer.go`, `rgb.go`, `rgb48.go` — conversion fast paths, staticcheck nits.
- `reader.go` — short-read fix, drop `ioutil`, error-string nit.
- `image_pix_slice.go` — `reflect.SliceHeader` → `unsafe.Slice`.
- `bench_test.go` — new benchmarks, drop `ioutil`.
- `testing_test.go`, `image_example_test.go` — staticcheck nits.
- `go.mod`, `go.sum` — Go 1.26 + dependency update.
- `README.md` — SSE4.1 baseline + ARM/Graviton notes.

---

## Task 1: Golden-test safety net

Locks decode/encode output so every later phase is provably behavior-preserving.

**Files:**
- Create: `golden_test.go`
- Create: `testdata/golden/decode_sha256.json`, `testdata/golden/encode_sha256.json`

- [ ] **Step 1: Create `golden_test.go`**

```go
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
	"testdata/3_webp_ll.png", "testdata/video-001.png", "testdata/tux.png",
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
}

func TestGoldenDecodeRGBA(t *testing.T) {
	got := map[string]string{}
	for _, name := range goldenWebP {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		m, err := DecodeRGBA(data)
		if err != nil {
			t.Fatalf("%s: DecodeRGBA: %v", name, err)
		}
		got[name] = sha256hex(m.Pix)
	}
	checkGolden(t, decodeGoldenFile, got)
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

// TestEncodeRoundTrip is version-independent: it survives the libwebp upgrade.
func TestEncodeRoundTrip(t *testing.T) {
	for _, name := range goldenPNG {
		m := loadPNG(t, name)
		var buf bytes.Buffer
		if err := Encode(&buf, m, &Options{Lossless: true}); err != nil {
			t.Fatalf("%s: encode: %v", name, err)
		}
		dec, err := DecodeRGBA(buf.Bytes())
		if err != nil {
			t.Fatalf("%s: re-decode: %v", name, err)
		}
		if dec.Bounds().Dx() != m.Bounds().Dx() || dec.Bounds().Dy() != m.Bounds().Dy() {
			t.Errorf("%s: round-trip size %v != %v", name, dec.Bounds(), m.Bounds())
		}
	}
}
```

- [ ] **Step 2: Generate golden data**

Run: `WEBP_GOLDEN_UPDATE=1 go test -run Golden -v`
Expected: PASS; `testdata/golden/decode_sha256.json` and `encode_sha256.json` created.

- [ ] **Step 3: Verify golden tests pass against committed data**

Run: `go test -run 'Golden|RoundTrip' -v`
Expected: PASS for `TestGoldenDecodeRGBA`, `TestGoldenEncode`, `TestEncodeRoundTrip`.

- [ ] **Step 4: Capture the performance baseline**

```bash
printf '#!/bin/bash\ncd %s\nexec go test "$@"\n' "$PWD" > /tmp/gt.sh && chmod +x /tmp/gt.sh
bash /tmp/gt.sh -run='^$' -bench=. -benchmem -count=10 > /tmp/bench-00-baseline.out 2>&1
```
Read `/tmp/bench-00-baseline.out`; confirm it contains `BenchmarkEncodeAndDecode`. Keep this file — every later phase is compared against the previous one with `benchstat`.

- [ ] **Step 5: Commit**

```bash
git add golden_test.go testdata/golden/
git commit -m "test: add decode/encode golden tests as optimization safety net"
```

---

## Task 2: Static-analysis cleanup & modernization (spec §4.8)

Behavior-preserving cleanup. No `go.mod` bump yet — uses only ≤1.17 APIs.

**Files:**
- Modify: `capi.go`, `image_pix_slice.go`, `reader.go`, `bench_test.go`, `rgb.go`, `rgb48.go`, `testing_test.go`, `image_example_test.go`

- [ ] **Step 1: Replace the 1<<30 array casts in `capi.go`**

In `capi.go`, every decode/encode/metadata function copies C memory with this pattern:
```go
copy(X, ((*[1 << 30]byte)(unsafe.Pointer(cptr)))[0:len(X):len(X)])
```
Replace **every occurrence** with:
```go
copy(X, unsafe.Slice((*byte)(unsafe.Pointer(cptr)), len(X)))
```
Affected functions (15 sites): `webpDecodeGray`, `webpDecodeRGB`, `webpDecodeRGBA`,
`webpEncodeGray`, `webpEncodeRGB`, `webpEncodeRGBA`, `webpEncodeLosslessGray`,
`webpEncodeLosslessRGB`, `webpEncodeLosslessRGBA`, `webpGetEXIF`, `webpGetICCP`,
`webpGetXMP`, `webpSetEXIF`, `webpSetICCP`, `webpSetXMP`, `webpDelEXIF`,
`webpDelICCP`, `webpDelXMP`. (`unsafe` is already imported.)

- [ ] **Step 2: Modernize `image_pix_slice.go`**

Replace the deprecated, GC-unsafe `reflect.SliceHeader` conversions. Canonical form,
shown for `Uint16s`:
```go
func (d PixSlice) Uint16s() (v []uint16) {
	if len(d) < 2 {
		return nil
	}
	return unsafe.Slice((*uint16)(unsafe.Pointer(&d[0])), len(d)/2)
}
```
Apply the same shape to each method — element type and length divisor per the table:

| Method | Elem type | Divisor |
|---|---|---|
| `Int8s` | `int8` | 1 |
| `Int16s` | `int16` | 2 |
| `Int32s` | `int32` | 4 |
| `Int64s` | `int64` | 8 |
| `Uint16s` | `uint16` | 2 |
| `Uint32s` | `uint32` | 4 |
| `Uint64s` | `uint64` | 8 |
| `Float32s` | `float32` | 4 |
| `Float64s` | `float64` | 8 |
| `Complex64s` | `complex64` | 8 |
| `Complex128s` | `complex128` | 16 |

For `AsPixSilce` and `Slice` (which take `interface{}`), keep `reflect` for the
length/cap math but build the result with `unsafe.Slice`:
```go
func AsPixSilce(slice interface{}) PixSlice {
	sv := reflect.ValueOf(slice)
	if sv.Len() == 0 {
		return nil
	}
	n := sv.Len() * int(sv.Type().Elem().Size())
	return unsafe.Slice((*byte)(unsafe.Pointer(sv.Pointer())), n)
}
```
Drop the now-unused `reflect` import only if no longer referenced; `Slice` and
`Value`/`SetValue` still use `reflect.Kind`, so it stays.

- [ ] **Step 3: Fix `reader.go` short-read bug + drop `ioutil` + error string**

`Load`: replace the manual `os.Open`/`f.Read` body with:
```go
func Load(name string) (m image.Image, err error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	if len(data) > (2 << 30) {
		return nil, errors.New("webp: Load, file size is too large (> 2GB)")
	}
	return DecodeRGBA(data)
}
```
`Decode`: `ioutil.ReadAll(r)` → `io.ReadAll(r)`.
`LoadConfig` / `DecodeConfig`: replace `f.Read(header)` / `r.Read(header)` with
`io.ReadFull`, tolerating short final reads:
```go
n, err := io.ReadFull(r, header)
if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
	return
}
header = header[:n]
```
Update imports: drop `io/ioutil`, keep `io`, `os`, `errors`.

- [ ] **Step 4: Drop `ioutil` in `bench_test.go`**

`ioutil.ReadFile` → `os.ReadFile`; remove the `io/ioutil` import.

- [ ] **Step 5: Clear remaining staticcheck nits**

- `rgb.go`: delete the bare `return` at the end of `Set` and `SetRGB` (S1023).
- `rgb48.go`: delete the bare `return` at the end of `Set` and `SetRGB48` (S1023).
- `image_example_test.go:126,150`: `_ = expr` → `expr` (S1005).
- `testing_test.go`: delete unused `tIsIntType`, `tIsUintType`, `tIsFloatType` (U1000).
- `writer.go`: delete the unused `colorModeler` interface type (U1000).

- [ ] **Step 6: Verify**

Run: `go build ./... && go vet ./... && ~/go/bin/staticcheck ./...`
Expected: build OK, vet clean, staticcheck reports **0** issues (outside `internal/`).

Run: `go test -run 'Golden|RoundTrip' ./...`
Expected: PASS — behavior unchanged.

- [ ] **Step 7: Commit**

```bash
git add -A
git commit -m "refactor: modernize unsafe/IO usage, fix short-read bug, clear staticcheck"
```

---

## Task 3: Go dependency update (spec §4.1)

**Files:** Modify `go.mod`, `go.sum`

- [ ] **Step 1: Bump the Go directive**

Edit `go.mod`: change `go 1.17` to `go 1.26.3`.

- [ ] **Step 2: Update dependencies**

```bash
go get -t -u all
go mod tidy
```

- [ ] **Step 3: Verify**

Run: `go build ./... && go test -run 'Golden|RoundTrip' ./...`
Expected: build OK, golden tests PASS.

- [ ] **Step 4: Commit**

```bash
git add go.mod go.sum
git commit -m "build: update to go 1.26.3 and refresh dependencies"
```

---

## Task 4: libwebp 1.4.0 → 1.6.0 upgrade (spec §4.2)

**STOP-AND-REPORT GATE:** if `gen_helper.go`'s CMakeLists parsing breaks because
1.6.0 restructured its build files and the fix is non-trivial, stop and report —
do not expand scope.

**Files:** Create `internal/libwebp-1.6.0/`; delete `internal/libwebp-1.4.0/`; modify `gen_helper.go`, `capi.go`; regenerate `z_*.c`.

- [ ] **Step 1: Fetch libwebp 1.6.0 source**

```bash
cd /tmp && rm -rf libwebp-src
git clone --depth 1 --branch v1.6.0 https://github.com/webmproject/libwebp libwebp-src
```
Expected: clone succeeds, `/tmp/libwebp-src/CMakeLists.txt` exists.

- [ ] **Step 2: Swap the vendored tree**

```bash
cd <repo-root>
rm -rf /tmp/libwebp-src/.git
mv internal/libwebp-1.4.0 /tmp/libwebp-1.4.0.bak
mv /tmp/libwebp-src internal/libwebp-1.6.0
```

- [ ] **Step 3: Update hardcoded paths**

`gen_helper.go`: replace both `internal/libwebp-1.4.0` strings with
`internal/libwebp-1.6.0`. Note `genIncludeFiles` slices `ss[i][23:]` to drop the
`internal/libwebp-1.4.0/` prefix — `internal/libwebp-1.6.0/` is the same length (23),
so no numeric change is needed. Verify by counting the prefix; fix the index if 1.6.0
ever differs in length.

`capi.go`: in the `#cgo` block, replace both
`-I./internal/libwebp-1.4.0/` and `-I./internal/libwebp-1.4.0/src/` with the
`1.6.0` paths.

- [ ] **Step 4: Regenerate the `z_*.c` wrappers**

```bash
rm -f z_libwebp_*.c
go run gen_helper.go
```
Expected: prints any removed files; new `z_libwebp_*.c` set written. Count them:
`ls z_libwebp_*.c | wc -l` (123 for 1.4.0 — may differ for 1.6.0; that is fine).

- [ ] **Step 5: Build**

Run: `go build ./...`
Expected: SUCCESS. If it fails on a missing/renamed source file, inspect 1.6.0's
`CMakeLists.txt` and `src/` layout, adjust `gen_helper.go`, regenerate. If the build
system was restructured beyond a small fix — invoke the STOP-AND-REPORT gate.

- [ ] **Step 6: Verify decode is unchanged; re-baseline encode**

Run: `go test -run TestGoldenDecodeRGBA ./...`
Expected: **PASS** — libwebp 1.6.0 decodes identically (deterministic, version-stable).
If decode output changed, that is a defect — stop and investigate.

Run: `go test -run 'TestEncodeRoundTrip' ./...`
Expected: PASS — all encoder outputs still valid and round-trip.

Regenerate the encode golden (1.6.0 intentionally improves compression):
```bash
WEBP_GOLDEN_UPDATE=1 go test -run TestGoldenEncode ./...
```
Inspect the diff of `testdata/golden/encode_sha256.json` — every entry is expected to
change. Confirm 1.6.0 output is not larger: compare encoded sizes before/after with a
quick check (decode each, re-encode, compare `len`). Document the size delta in the
commit message.

- [ ] **Step 7: Benchmark + cleanup**

```bash
bash /tmp/gt.sh -run='^$' -bench=. -benchmem -count=10 > /tmp/bench-04-libwebp160.out 2>&1
~/go/bin/benchstat /tmp/bench-00-baseline.out /tmp/bench-04-libwebp160.out
rm -rf /tmp/libwebp-1.4.0.bak
```
Expected: no regression; possible improvement from 1.6.0's x86/lossless work.

- [ ] **Step 8: Commit**

```bash
git add -A
git commit -m "build: upgrade vendored libwebp 1.4.0 -> 1.6.0, regenerate cgo sources"
```

---

## Task 5: CGo build flags — SSE4.1 + NDEBUG (spec §4.3)

**Files:** Modify `capi.go`

- [ ] **Step 1: Add the flags**

In `capi.go`'s `#cgo` block, change the flags line and add an arch-scoped line:
```c
#cgo CFLAGS: -Wno-pointer-sign -DWEBP_USE_THREAD -DNDEBUG
#cgo amd64,386 CFLAGS: -msse4.1
```
`-DNDEBUG` strips libwebp `assert()` from hot loops. `-msse4.1` (amd64/386 only)
activates libwebp's SSE4.1 DSP units; ARM64 already uses NEON by default.

- [ ] **Step 2: Verify correctness**

Run: `go build ./... && go test -run 'Golden|RoundTrip' ./...`
Expected: build OK; **all golden tests PASS** — SIMD output equals scalar output in libwebp.

- [ ] **Step 3: Verify the -msse4.1 flag reaches the compiler**

```bash
go clean -cache
go build -x ./... 2>&1 | grep -m1 -- '-msse4.1'
```
Expected: a clang invocation line containing `-msse4.1` (a forced clean build shows
the real compiler commands). If empty, the `#cgo amd64,386 CFLAGS` line is wrong.

- [ ] **Step 4: Benchmark**

```bash
bash /tmp/gt.sh -run='^$' -bench=. -benchmem -count=10 > /tmp/bench-05-simd.out 2>&1
~/go/bin/benchstat /tmp/bench-04-libwebp160.out /tmp/bench-05-simd.out
```
Expected: decode/encode time/op improved; no regression.

- [ ] **Step 5: Commit**

```bash
git add capi.go
git commit -m "perf: enable SSE4.1 DSP routines and -DNDEBUG in cgo build"
```

---

## Task 6: Encoder rewrite — WebPConfig/WebPPicture + threading (spec §4.4)

**Files:** Modify `internal/src/webp.c`

- [ ] **Step 1: Add the shared encode helper**

In `internal/src/webp.c`, add this static helper above `webpEncodeGray`:
```c
// encode_picture is the shared encoder for all webpEncode* entry points.
// It mirrors the simple-API defaults (WEBP_PRESET_DEFAULT) so output stays
// byte-identical to WebPEncodeRGB/RGBA/Lossless* within a libwebp version,
// and adds multi-threaded encoding via config.thread_level.
static uint8_t* encode_picture(
	const uint8_t* pix, int width, int height, int stride,
	int channels, int lossless, int exact, float quality_factor,
	size_t* output_size
) {
	WebPConfig config;
	WebPPicture pic;
	WebPMemoryWriter wrt;
	int ok;

	*output_size = 0;
	if (!WebPConfigPreset(&config, WEBP_PRESET_DEFAULT, quality_factor)) {
		return NULL;
	}
	config.lossless = lossless;
	config.exact = exact;
	config.thread_level = 1;
	if (!WebPValidateConfig(&config) || !WebPPictureInit(&pic)) {
		return NULL;
	}
	pic.use_argb = lossless ? 1 : 0;
	pic.width = width;
	pic.height = height;
	pic.writer = WebPMemoryWrite;
	pic.custom_ptr = &wrt;
	WebPMemoryWriterInit(&wrt);

	if (channels == 3) {
		ok = WebPPictureImportRGB(&pic, pix, stride);
	} else {
		ok = WebPPictureImportRGBA(&pic, pix, stride);
	}
	ok = ok && WebPEncode(&config, &pic);

	WebPPictureFree(&pic);
	if (!ok) {
		WebPMemoryWriterClear(&wrt);
		return NULL;
	}
	*output_size = wrt.size;
	return wrt.mem;
}
```

- [ ] **Step 2: Rewrite the encode entry points**

Replace the bodies (keep the existing signatures from `webp.h`):
```c
uint8_t* webpEncodeRGB(const uint8_t* rgb, int width, int height, int stride,
		float quality_factor, size_t* output_size) {
	return encode_picture(rgb, width, height, stride, 3, 0, 0, quality_factor, output_size);
}
uint8_t* webpEncodeRGBA(const uint8_t* rgba, int width, int height, int stride,
		float quality_factor, size_t* output_size) {
	return encode_picture(rgba, width, height, stride, 4, 0, 0, quality_factor, output_size);
}
uint8_t* webpEncodeLosslessRGB(const uint8_t* rgb, int width, int height, int stride,
		size_t* output_size) {
	return encode_picture(rgb, width, height, stride, 3, 1, 0, 100.0f, output_size);
}
```
`webpEncodeGray` / `webpEncodeLosslessGray`: keep the existing gray→RGB expansion
loop, but replace the final `WebPEncodeRGB`/`WebPEncodeLosslessRGB` call with
`encode_picture(rgb, width, height, width*3, 3, /*lossless*/0 or 1, 0, quality, output_size)`.
Leave `webpEncodeLosslessRGBA` as-is (already uses this pattern) **or** route it
through `encode_picture` with `channels=4, lossless=1, exact=exact, quality=100` —
either is acceptable; prefer routing it through for DRY, but only if Step 3 stays green.

- [ ] **Step 3: Verify byte-identical encode output**

Run: `go build ./... && go test -run 'Golden|RoundTrip' ./...`
Expected: **`TestGoldenEncode` PASS** — the rewrite reproduces the 1.6.0 simple-API
bytes. If a lossless case differs, the helper's config does not match the simple API:
inspect `internal/libwebp-1.6.0/src/enc/webp_enc.c` (`WebPEncodeLosslessRGB`) for the
exact quality/method it uses and match it. Only if it genuinely cannot match,
re-baseline that entry with `WEBP_GOLDEN_UPDATE=1` and note why in the commit.

- [ ] **Step 4: Benchmark**

```bash
bash /tmp/gt.sh -run='^$' -bench=. -benchmem -count=10 > /tmp/bench-06-encoder.out 2>&1
~/go/bin/benchstat /tmp/bench-05-simd.out /tmp/bench-06-encoder.out
```
Expected: `EncodeAndDecode` time/op improved or flat (threaded encode).

- [ ] **Step 5: Commit**

```bash
git add internal/src/webp.c
git commit -m "perf: rewrite encoders on WebPConfig/WebPPicture with threading"
```

---

## Task 7: Encode conversion fast paths (spec §4.5)

Kills the ~240k allocs/op. **Files:** Modify `writer.go`, `rgb.go`.

- [ ] **Step 1: Rewrite `toRGBAImage` and `toGrayImage` in `writer.go`**

Add `"image/draw"` to the imports. Replace both functions:
```go
func toGrayImage(m image.Image) *image.Gray {
	if m, ok := m.(*image.Gray); ok {
		return m
	}
	b := m.Bounds()
	gray := image.NewGray(b)
	draw.Draw(gray, b, m, b.Min, draw.Src)
	return gray
}

func toRGBAImage(m image.Image) *image.RGBA {
	if m, ok := m.(*image.RGBA); ok {
		return m
	}
	b := m.Bounds()
	rgba := image.NewRGBA(b)
	draw.Draw(rgba, b, m, b.Min, draw.Src)
	return rgba
}
```
Remove the now-unused `color` import from `writer.go` only if nothing else uses it
(`adjustImage` does not; check `Options`/`colorModeler` were removed in Task 2 — but
`writer.go` still imports `image/color` for the `colorModeler` that was deleted, so
drop `image/color` if unreferenced).

- [ ] **Step 2: Rewrite `NewRGBImageFrom` in `rgb.go`**

Add `"image/draw"` to imports. Replace the function:
```go
func NewRGBImageFrom(m image.Image) *RGBImage {
	if m, ok := m.(*RGBImage); ok {
		return m
	}
	b := m.Bounds()
	rgb := NewRGBImage(b)

	// draw.Draw has zero-allocation fast paths for all common source types;
	// fall through it into an RGBA buffer, then drop alpha.
	src, ok := m.(*image.RGBA)
	if !ok {
		tmp := image.NewRGBA(b)
		draw.Draw(tmp, b, m, b.Min, draw.Src)
		src = tmp
	}
	w, h := b.Dx(), b.Dy()
	for y := 0; y < h; y++ {
		srow := src.Pix[y*src.Stride:]
		drow := rgb.XPix[y*rgb.XStride:]
		for x := 0; x < w; x++ {
			drow[x*3+0] = srow[x*4+0]
			drow[x*3+1] = srow[x*4+1]
			drow[x*3+2] = srow[x*4+2]
		}
	}
	return rgb
}
```

- [ ] **Step 3: Verify behavior unchanged**

Run: `go build ./... && go test ./...`
Expected: all tests PASS, including `TestGoldenEncode` (premultiplied RGB output is
bit-identical to the old `At()`/`Set()` path).

- [ ] **Step 4: Benchmark the allocation collapse**

```bash
bash /tmp/gt.sh -run='^$' -bench=EncodeAndDecode -benchmem -count=10 > /tmp/bench-07-convert.out 2>&1
~/go/bin/benchstat /tmp/bench-06-encoder.out /tmp/bench-07-convert.out
```
Expected: `EncodeAndDecode` allocs/op drops from ~240,821 to under ~1,000.

- [ ] **Step 5: Commit**

```bash
git add writer.go rgb.go
git commit -m "perf: convert images via image/draw fast paths, eliminate per-pixel allocs"
```

---

## Task 8: Decode-into-buffer (spec §4.6)

**Files:** Modify `internal/src/webp.c`, `internal/include/webp.h`, `capi.go`.

- [ ] **Step 1: Add decode-into C functions**

In `internal/src/webp.c`, add:
```c
int webpDecodeRGBInto(const uint8_t* data, size_t data_size,
		int width, int height, int outStride, uint8_t* out) {
	WebPDecoderConfig config;
	if (!WebPInitDecoderConfig(&config)) { return -1; }
	config.options.use_threads = 1;
	config.output.colorspace = MODE_RGB;
	config.output.u.RGBA.rgba = out;
	config.output.u.RGBA.stride = outStride;
	config.output.u.RGBA.size = (size_t)outStride * height;
	config.output.is_external_memory = 1;
	return WebPDecode(data, data_size, &config);
}

int webpDecodeRGBAInto(const uint8_t* data, size_t data_size,
		int width, int height, int outStride, uint8_t* out) {
	WebPDecoderConfig config;
	if (!WebPInitDecoderConfig(&config)) { return -1; }
	config.options.use_threads = 1;
	config.output.colorspace = MODE_RGBA;
	config.output.u.RGBA.rgba = out;
	config.output.u.RGBA.stride = outStride;
	config.output.u.RGBA.size = (size_t)outStride * height;
	config.output.is_external_memory = 1;
	return WebPDecode(data, data_size, &config);
}

int webpDecodeGrayInto(const uint8_t* data, size_t data_size,
		int width, int height, int outStride, uint8_t* out) {
	WebPDecoderConfig config;
	if (!WebPInitDecoderConfig(&config)) { return -1; }
	config.options.use_threads = 1;
	config.output.colorspace = MODE_YUV;
	int status = WebPDecode(data, data_size, &config);
	if (status != VP8_STATUS_OK) { return status; }
	int yStride = config.output.u.YUVA.y_stride;
	const uint8_t* src = config.output.u.YUVA.y;
	uint8_t* dst = out;
	for (int i = 0; i < height; ++i) {
		memmove(dst, src, width);
		src += yStride;
		dst += outStride;
	}
	WebPFreeDecBuffer(&config.output);
	return status;
}
```

- [ ] **Step 2: Declare them in `internal/include/webp.h`**

Add next to the existing `webpDecode*ToSize` declarations:
```c
int webpDecodeRGBInto(const uint8_t* data, size_t data_size,
	int width, int height, int outStride, uint8_t* out);
int webpDecodeRGBAInto(const uint8_t* data, size_t data_size,
	int width, int height, int outStride, uint8_t* out);
int webpDecodeGrayInto(const uint8_t* data, size_t data_size,
	int width, int height, int outStride, uint8_t* out);
```

- [ ] **Step 3: Add Go decode-into helpers in `capi.go`**

Add a shared helper and rewrite the three decode functions:
```go
// webpDecodeInto decodes data into dst (already sized w*h*channels) in place.
func webpDecodeInto(data, dst []byte, w, h, channels int) error {
	var res C.int
	src := (*C.uint8_t)(unsafe.Pointer(&data[0]))
	out := (*C.uint8_t)(unsafe.Pointer(&dst[0]))
	switch channels {
	case 1:
		res = C.webpDecodeGrayInto(src, C.size_t(len(data)), C.int(w), C.int(h), C.int(w), out)
	case 3:
		res = C.webpDecodeRGBInto(src, C.size_t(len(data)), C.int(w), C.int(h), C.int(3*w), out)
	case 4:
		res = C.webpDecodeRGBAInto(src, C.size_t(len(data)), C.int(w), C.int(h), C.int(4*w), out)
	}
	if res != C.VP8_STATUS_OK {
		return errors.New("webpDecodeInto: decode failed")
	}
	return nil
}
```
Rewrite `webpDecodeRGBA` (and analogously `webpDecodeRGB` with channels=3,
`webpDecodeGray` with channels=1):
```go
func webpDecodeRGBA(data []byte) (pix []byte, width, height int, err error) {
	if len(data) == 0 {
		return nil, 0, 0, errors.New("webpDecodeRGBA: bad arguments")
	}
	w, h, _, err := webpGetInfo(data)
	if err != nil {
		return nil, 0, 0, err
	}
	if w <= 0 || h <= 0 {
		return nil, 0, 0, errors.New("webpDecodeRGBA: bad dimensions")
	}
	pix = make([]byte, w*h*4)
	if err = webpDecodeInto(data, pix, w, h, 4); err != nil {
		return nil, 0, 0, err
	}
	return pix, w, h, nil
}
```

- [ ] **Step 4: Verify decode is byte-identical**

Run: `go build ./... && go test -run 'Golden|RoundTrip' ./...`
Expected: **`TestGoldenDecodeRGBA` PASS** — identical pixels, fewer copies.

- [ ] **Step 5: Benchmark**

```bash
bash /tmp/gt.sh -run='^$' -bench='Decode' -benchmem -count=10 > /tmp/bench-08-decodeinto.out 2>&1
~/go/bin/benchstat /tmp/bench-07-convert.out /tmp/bench-08-decodeinto.out
```
Expected: `DecodeRGB`/`DecodeRGBA`/`DecodeGray` time/op improved (one fewer full-image
malloc + copy + free).

- [ ] **Step 6: Commit**

```bash
git add internal/src/webp.c internal/include/webp.h capi.go
git commit -m "perf: decode directly into the Go buffer with threaded WebPDecode"
```

---

## Task 9: New opt-in zero-allocation API (spec §4.7)

**Files:** Create `buffer.go`; modify `capi.go` (export the internal helper if needed).

- [ ] **Step 1: Write the failing test**

Append to `golden_test.go` (or create `buffer_test.go`):
```go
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
```

- [ ] **Step 2: Run it — verify it fails**

Run: `go test -run TestDecodeRGBAInto ./...`
Expected: FAIL — `DecodeRGBAInto` undefined.

- [ ] **Step 3: Create `buffer.go`**

```go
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
```
Note: `webpDecodeInto` validates dimensions match the buffer; `DecodeRGBAInto`
requires `dst.Stride == 4*w` so the C decode (which writes a tight `4*w` stride) is
correct. Sub-images with a wider stride are rejected by design.

- [ ] **Step 4: Run the test — verify it passes**

Run: `go test -run TestDecodeRGBAInto ./...`
Expected: PASS.

- [ ] **Step 5: Full regression**

Run: `go test ./...`
Expected: all PASS.

- [ ] **Step 6: Commit**

```bash
git add buffer.go golden_test.go
git commit -m "feat: add DecodeRGBAInto/RGBInto/GrayInto zero-allocation decode API"
```

---

## Task 10: Benchmark coverage (spec §4.10)

**Files:** Modify `bench_test.go`

- [ ] **Step 1: Add path-specific benchmarks**

Append to `bench_test.go` (it already imports `bytes`, `os`/`testing`):
```go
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
```
Add imports `image`, `image/color`, `image/draw`, `image/png`, `os` to `bench_test.go` as needed.

- [ ] **Step 2: Verify the benchmarks run**

```bash
bash /tmp/gt.sh -run='^$' -bench='EncodeRGBA_FromNRGBA|DecodeRGBAInto' -benchmem -count=3 > /tmp/bench-10-new.out 2>&1
```
Read `/tmp/bench-10-new.out`; expected: both benchmarks report results, no errors.

- [ ] **Step 3: Full before/after comparison**

```bash
bash /tmp/gt.sh -run='^$' -bench=. -benchmem -count=10 > /tmp/bench-10-final.out 2>&1
~/go/bin/benchstat /tmp/bench-00-baseline.out /tmp/bench-10-final.out
```
Save this benchstat output — it is the headline result for the final summary.

- [ ] **Step 4: Commit**

```bash
git add bench_test.go
git commit -m "test: add benchmarks for conversion fast paths and decode-into"
```

---

## Task 11: ARM64 / Graviton verification & README (spec §4.9)

**Files:** Create `bench/run_graviton.sh`; modify `README.md`.

- [ ] **Step 1: Verify the ARM64 build stays green**

```bash
CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 go build ./...
```
Expected: SUCCESS — confirms NEON DSP files compile and `-msse4.1` is correctly
scoped to `amd64,386` (no ARM breakage).

- [ ] **Step 2: Create a Graviton benchmark script**

Create `bench/run_graviton.sh`:
```bash
#!/bin/bash
# Run on an AWS Graviton (arm64 Linux) instance to measure ARM gains.
# Usage: bash bench/run_graviton.sh
set -e
echo "host: $(uname -m) $(nproc) cpus"
go version
go test -run='^$' -bench=. -benchmem -count=10 | tee /tmp/webp-graviton.out
echo "saved: /tmp/webp-graviton.out"
```
`chmod +x bench/run_graviton.sh`.

- [ ] **Step 3: Update `README.md`**

Add a section documenting:
- Minimum x86-64 CPU is now **SSE4.1** (Intel Nehalem 2008 / AMD Bulldozer 2011).
- ARM64 uses libwebp's NEON paths automatically; all optimizations except the
  x86 SSE4.1 flag are architecture-neutral and apply to AWS Graviton.
- The new `DecodeRGBAInto`/`DecodeRGBInto`/`DecodeGrayInto` API for buffer reuse.
- Optional Graviton tuning: building with `CGO_CFLAGS="-O2 -mcpu=neoverse-v1"` (or
  `neoverse-n1`/`neoverse-v2`) tunes for a specific Graviton generation — not the
  default, as it pins the binary to one CPU family.

- [ ] **Step 4: Verify**

Run: `go build ./... && go test ./...`
Expected: all PASS.

- [ ] **Step 5: Commit**

```bash
git add bench/run_graviton.sh README.md
git commit -m "docs: document SSE4.1 baseline, ARM/Graviton notes, decode-into API"
```

---

## Final verification

- [ ] `go build ./...` — SUCCESS
- [ ] `go vet ./...` — clean
- [ ] `~/go/bin/staticcheck ./...` — 0 issues outside `internal/`
- [ ] `go test ./...` — all PASS (golden decode + encode + round-trip + new API)
- [ ] `CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 go build ./...` — SUCCESS
- [ ] `benchstat /tmp/bench-00-baseline.out /tmp/bench-10-final.out` — report deltas
- [ ] Write a summary: per-benchmark time/op and allocs/op deltas, the libwebp
      encode-size change, and the confirmed SSE4.1/threading wins.

## Spec coverage check

| Spec section | Task |
|---|---|
| §4.1 Go dependency update | Task 3 |
| §4.2 libwebp 1.6.0 upgrade | Task 4 |
| §4.3 CGo build flags | Task 5 |
| §4.4 Encoder rewrite | Task 6 |
| §4.5 Encode conversion fast paths | Task 7 |
| §4.6 Decode-into-buffer | Task 8 |
| §4.7 New opt-in API | Task 9 |
| §4.8 Modernization & correctness | Task 2 |
| §4.9 ARM64/Graviton verification | Task 11 |
| §4.10 Benchmark coverage | Task 10 |
| §5 Golden tests & gating | Task 1; gates in every task |
