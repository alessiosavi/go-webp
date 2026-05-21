# go-webp Performance Optimization — Design Spec

**Date:** 2026-05-21
**Target:** `github.com/chai2010/webp` — a CGo wrapper that compiles vendored libwebp from source (123 generated `z_*.c` files).
**Status:** Design approved; in implementation planning.

## 1. Goal

Increase encode/decode throughput and eliminate allocation overhead in the Go
wrapper and the C glue layer, while keeping observable behavior unchanged and the
public API backward-compatible.

## 2. Baseline

Measured on Intel Core i7-8850H, darwin/amd64, go 1.26.3, `-count=6`:

| Benchmark | Time/op | Bytes/op | Allocs/op |
|---|---|---|---|
| GetInfo | ~130 ns | 48 | 1 |
| DecodeGray (~120k px) | ~2.16 ms | 122,952 | 3 |
| DecodeRGB | ~1.92 ms | 368,714 | 3 |
| DecodeRGBA | ~1.95 ms | 483,402 | 3 |
| DecodeRGBAToSize (32×32) | ~2.1 ms | 4,160 | 2 |
| **EncodeAndDecode** | **~39.8 ms** | **1.99 MB** | **240,821** |

Static analysis: `go vet` clean; `staticcheck` reports 11 minor issues; the build
compiles all libwebp `z_*.c` at `-O2 -g` with **SSE4.1 routines compiled out**
(no `-msse4.1`) and **assertions enabled** (no `-DNDEBUG`).

Root cause of the 240,821 allocs/op: `toRGBAImage` converts non-RGBA images with a
per-pixel `At()`/`Set()` interface loop — roughly two heap allocations per pixel.

Toolchain checks: `darwin/arm64` CGo cross-build succeeds (ARM/NEON code paths are
correct); `linux/arm64` cross-build is not possible from this host (no
`aarch64-linux-gnu` toolchain) — see §4.9. Latest libwebp is **v1.6.0** (2025-07),
declared binary-compatible with 1.x, with x86 optimization, lossless, and
multithreading improvements.

## 3. Constraints (decided)

- **Full-stack scope:** Go wrapper, C glue (`internal/src/webp.c`,
  `internal/include/webp.h`), and CGo build flags.
- **CPU baseline:** SSE4.1 enabled → minimum x86-64 is Intel Nehalem (2008) / AMD
  Bulldozer (2011). To be documented in the README. ARM64 already auto-enables NEON.
- **New public API:** allowed, additive only — every existing exported signature is
  unchanged.
- **Encoder:** full `WebPConfig`/`WebPPicture` rewrite of all encode paths, enabling
  threaded encoding.
- **`go.mod` update to `go 1.26.3`** — `go get -v -t -u all ./...`
- **Modify** vendored libwebp under `internal/libwebp-1.4.0/` if easy to upgrade with latest version/enhancments and compatible.
- **Output preservation:** decode output stays bit-identical across every phase
  (including the libwebp upgrade — decoding is deterministic and version-stable).
  Encode output stays byte-identical *within* a libwebp version; the libwebp 1.6.0
  upgrade is expected to change encoded bytes (improved compression) and re-baselines
  the encode golden — see §5.

## 4. Changes

Each change is an independently testable unit. Numbered in execution order.

### 4.1 Go dependency update — `go.mod`, `go.sum`

- Set the `go` directive to `1.26.3`.
- `go get -t -u all` to update dependencies (`golang.org/x/image`), then `go mod tidy`.
- Verify `go build ./...` and `go test ./...` still pass.
- Bumping past Go 1.21 makes `reflect.SliceHeader` officially deprecated — its
  cleanup folds into §4.8.

### 4.2 libwebp 1.4.0 → 1.6.0 upgrade — `internal/`, `gen_helper.go`, `capi.go`

The user qualified this "if easy and possible." 1.6.0 is binary-compatible with a
stable C API, so the glue in `internal/src/webp.c` should need no changes.

- Fetch libwebp v1.6.0 source; place under `internal/libwebp-1.6.0/`, remove
  `internal/libwebp-1.4.0/`.
- Update hardcoded paths: `gen_helper.go` (`parseCMakeListsTxt`/`findFiles` paths)
  and `capi.go` `#cgo CFLAGS -I` includes.
- Re-run `go generate` to regenerate the `z_*.c` set (count may change if 1.6.0
  added/removed source files).
- **Gate:** if `gen_helper.go`'s `CMakeLists.txt` parsing breaks because 1.6.0
  restructured its build files, and the fix is non-trivial, stop and report rather
  than expanding scope — per the "if easy" qualifier.
- Check whether 1.6.0 ships `*_avx2.c` DSP files; if so, note it for a possible
  future change (AVX2 stays out of scope here — it would raise the x86 baseline to
  Haswell/2013).

### 4.3 CGo build flags — `capi.go`

Add to the `#cgo` block:
- `#cgo amd64,386 CFLAGS: -msse4.1` — activates libwebp's SSE4.1 DSP translation
  units, currently dead code. libwebp's runtime CPU dispatch still guards *use*; the
  flag only governs *compilation*.
- `#cgo CFLAGS: -DNDEBUG` — compiles out libwebp `assert()` calls in hot DSP loops.

No change for ARM64 (NEON is baseline). Optional `#cgo arm CFLAGS: -mfpu=neon` for
32-bit ARM is noted but not required.

### 4.4 Encoder rewrite — `internal/src/webp.c`, `internal/include/webp.h`

Replace the simple-API encode functions (`webpEncodeRGB`, `webpEncodeRGBA`,
`webpEncodeGray`, `webpEncodeLosslessRGB`, `webpEncodeLosslessGray`) with a single
shared helper built on `WebPConfig` + `WebPPicture` + `WebPMemoryWriter` +
`WebPEncode` — the pattern already used by `webpEncodeLosslessRGBA`.

The helper:
- `WebPConfigPreset(&config, WEBP_PRESET_DEFAULT, quality)` — identical defaults to
  the simple API, so output is byte-identical within a libwebp version.
- Sets `config.lossless`, `config.exact`, and **`config.thread_level = 1`**
  (threaded encoding; deterministic, output-identical).
- `WebPValidateConfig` before encoding.
- `pic.use_argb = lossless ? 1 : 0`; `WebPPictureImportRGB`/`ImportRGBA` per channel
  count; encodes via `WebPMemoryWriter`.
- Gray keeps the existing gray→RGB expansion (preserves byte-identical output), then
  feeds RGB into the helper.

Existing C signatures in `webp.h` are preserved so `capi.go` needs no signature
churn for these.

### 4.5 Encode conversion fast paths — `writer.go`, `rgb.go`

- `toRGBAImage`: replace the per-pixel loop with
  `draw.Draw(dst, b, src, b.Min, draw.Src)`. The stdlib `image/draw` package has
  zero-allocation fast paths for NRGBA→RGBA, YCbCr→RGBA, Gray→RGBA, etc.; output is
  bit-identical to the current premultiply path.
- `toGrayImage`: same treatment with an `*image.Gray` destination.
- `NewRGBImageFrom`: RGB (3-channel) is not a stdlib draw target — keep a loop, but
  type-switch on `*image.RGBA`, `*image.NRGBA`, `*image.YCbCr`, `*image.Gray` and
  copy/convert directly from the raw pixel slice. The generic `At()` loop remains
  only as the fallback for exotic types.

Expected: `EncodeAndDecode` allocs/op from ~240,821 to <1,000.

### 4.6 Decode-into-buffer — `internal/src/webp.c`, `capi.go`

New C functions decode directly into a caller-supplied buffer instead of
C-`malloc` + `copy` + C-`free`:
- RGB/RGBA: `WebPDecode` with `config.output.u.RGBA.rgba` pointing at the Go slice,
  `is_external_memory = 1`, no scaling, **`config.options.use_threads = 1`** —
  reusing the proven `webpDecodeRGB/RGBAToSize` pattern minus the rescale.
- Gray: `WebPDecode` with `MODE_YUV`, then copy the Y plane into the Go slice (one
  copy; removes the intermediate C `gray` buffer).

`capi.go` decode flow becomes: `WebPGetInfo` (cheap header parse) → `make` the Go
slice → decode in place. This removes one full-image C `malloc`, one full-image
`copy`, and one C `free` per decode, and adds threaded decoding.

### 4.7 New opt-in API — new file `buffer.go`

Additive, backward-compatible:
- `DecodeRGBAInto(data []byte, dst *image.RGBA) error`
- `DecodeRGBInto(data []byte, dst *RGBImage) error`
- `DecodeGrayInto(data []byte, dst *image.Gray) error`

Each validates that `dst` bounds match the WebP header dimensions and decodes into
`dst.Pix`. Callers that reuse one destination image across calls get a
zero-allocation steady state — the target use case is high-throughput servers.

### 4.8 Modernization & correctness — `capi.go`, `reader.go`, `image_pix_slice.go`, `rgb.go`, `rgb48.go`, tests

- Replace every `(*[1 << 30]byte)(unsafe.Pointer(cptr))[:n:n]` with
  `unsafe.Slice((*byte)(unsafe.Pointer(cptr)), n)` — removes a real latent 1 GiB
  output-size cap and adopts the canonical form.
- Modernize `image_pix_slice.go`'s deprecated, GC-unsafe `reflect.SliceHeader`
  conversions to `unsafe.Slice` (now flagged by `staticcheck` SA1019 under go 1.26).
- `reader.go` `Load`: `f.Read(data)` → `os.ReadFile` / `io.ReadFull` — fixes a
  short-read bug.
- `LoadConfig` / `DecodeConfig`: read the header with `io.ReadFull` tolerating
  `io.ErrUnexpectedEOF` for sub-32-byte inputs.
- Drop deprecated `io/ioutil` in favor of `io` / `os`.
- Clear the 11 `staticcheck` findings: `S1005` (blank assigns in tests), `ST1005`
  (error-string punctuation in `reader.go`), `S1023` (redundant returns in
  `rgb.go`/`rgb48.go`), `U1000` (unused `colorModeler`, `tIsIntType`, etc.).

### 4.9 ARM64 / Graviton verification — `bench/`, README

This host cannot produce real Graviton numbers (no `linux/arm64` CGo toolchain, and
arm64-linux binaries cannot run on amd64-darwin). Deliverable instead:

- Confirm `darwin/arm64` CGo build stays green (proves NEON DSP files compile and
  the `#cgo` arch-gating is correct — `-msse4.1` is scoped `amd64,386`).
- Provide a self-contained, arch-neutral benchmark script the user runs on a
  Graviton (Graviton2/3/4) instance.
- Analysis: every change except §4.3's `-msse4.1` is architecture-neutral and
  benefits Graviton equally; ARM64 already runs libwebp's NEON paths by default, so
  the §4.3 gap does not exist there. Document an *optional* `-mcpu=neoverse-*`
  tuning knob (not default — it pins the binary to a CPU generation).

### 4.10 Benchmark coverage — `bench_test.go`

Add benchmarks that exercise the optimized paths and guard against regressions:
- `EncodeRGBA`/`EncodeRGB`/`EncodeGray` from `*image.NRGBA`, `*image.YCbCr`, and
  `*image.Gray` sources (the §4.5 conversion fast paths).
- `DecodeRGBAInto` / buffer reuse (the §4.7 API).
- Decode and encode of a larger image (`testdata/photo.lossy.webp`,
  `testdata/blue-purple-pink-large.png`).

## 5. Phasing & verification

Phases land in order; each is gated before proceeding.

1. **§4.8 modernization** + golden-test infrastructure — safe cleanup, no behavior
   change. Establishes the decode-golden and encode-golden tests up front.
2. **§4.1 Go dependency update.**
3. **§4.2 libwebp 1.6.0 upgrade.**
4. **§4.3 CGo build flags** — SSE4.1 + `-DNDEBUG`.
5. **§4.4 encoder rewrite** + **§4.5 conversion fast paths**.
6. **§4.6 decode-into** + **§4.7 new API**.
7. **§4.9 ARM64/Graviton verification.**
8. **§4.10 benchmarks** are added alongside the phase that first needs them.

**Two golden tests** (created in phase 1):
- *Decode golden* — decodes fixed `.webp` inputs, asserts pixel output is
  byte-identical to committed references. This invariant must hold in **every**
  phase, including the libwebp upgrade.
- *Encode golden* — encodes fixed images, asserts byte-identical output. Holds
  within a libwebp version. **Phase 3 (libwebp upgrade) is the one exception:** the
  encoder changes, so the encode golden is regenerated; that phase instead verifies
  every encoder output is a valid WebP that round-trips correctly and whose
  compressed size does not regress (≤ the 1.4.0 size). Phases 4–6 then re-assert
  byte-identity against the regenerated 1.6.0 golden.

**Gate for every phase:**
- `go test ./...` stays green.
- Decode golden passes; encode golden passes (or is regenerated per the rule above).
- `benchstat` over `-count=10` (this laptop is thermally noisy) compares the phase
  against the previous baseline; an unexplained regression blocks the phase.

## 6. Risks

| Risk | Mitigation |
|---|---|
| `-msse4.1` autovectorizes scalar code → SIGILL on pre-2008 CPUs | Accepted baseline; documented in README. |
| Encoder rewrite changes output bytes | Same `WEBP_PRESET_DEFAULT` config; encode golden enforces byte-identity within the libwebp version. |
| Threaded encode/decode non-determinism | libwebp threading is deterministic by design; golden tests confirm. |
| `WebPDecode` external-memory misuse corrupts memory | Buffer sized from `WebPGetInfo`; bounds validated in Go before the C call. |
| libwebp 1.6.0 restructured its build files → `gen_helper.go` parsing breaks | Phase 3 has an explicit stop-and-report gate; the upgrade is the only "if easy" item. |
| libwebp 1.6.0 decode output differs from 1.4.0 | Not expected (deterministic, version-stable); decode golden confirms across the upgrade. |
| Dependency update pulls a breaking `x/image` change | `go test ./...` gate; `x/image` is a test/bench-only dependency. |
| Laptop benchmark noise hides real deltas | `benchstat`, `-count=10`, report confidence intervals. |

## 7. Out of scope

- AVX2 paths — revisit after the 1.6.0 upgrade depending on which `*_avx2.c` files
  ship; enabling AVX2 would raise the x86 baseline to Haswell (2013), beyond the
  agreed SSE4.1 baseline.
- Animated WebP, custom encoder write callbacks into Go memory.
- Running benchmarks on real Graviton hardware (host limitation — see §4.9).
