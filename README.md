webp
=====

```
██╗    ██╗███████╗██████╗ ██████╗
██║    ██║██╔════╝██╔══██╗██╔══██╗
██║ █╗ ██║█████╗  ██████╔╝██████╔╝
██║███╗██║██╔══╝  ██╔══██╗██╔═══╝
╚███╔███╔╝███████╗██████╔╝██║
 ╚══╝╚══╝ ╚══════╝╚═════╝ ╚═╝
```


[![Build Status](https://github.com/chai2010/webp/actions/workflows/test.yml/badge.svg)](https://github.com/chai2010/webp/actions/workflows/test.yml)
[![GoDoc](https://godoc.org/github.com/chai2010/webp?status.svg)](https://pkg.go.dev/github.com/chai2010/webp)
[![GitHub release](https://img.shields.io/github/v/tag/chai2010/webp.svg?label=release)](https://github.com/chai2010/webp/releases)
[![license](https://img.shields.io/github/license/chai2010/webp.svg)](https://github.com/chai2010/webp/blob/master/LICENSE)

Benchmark
=========

![](bench/benchmark_result.png)


Install
=======

Install `GCC` or `MinGW` ([download here](http://tdm-gcc.tdragon.net/download)) at first,
and then run these commands:

1. `go get github.com/chai2010/webp`
2. `go run hello.go`


Example
=======

This is a simple example:

```Go
package main

import (
	"bytes"
	"fmt"
	"io/ioutil"
	"log"

	"github.com/chai2010/webp"
)

func main() {
	var buf bytes.Buffer
	var width, height int
	var data []byte
	var err error

	// Load file data
	if data, err = ioutil.ReadFile("./testdata/1_webp_ll.webp"); err != nil {
		log.Println(err)
	}

	// GetInfo
	if width, height, _, err = webp.GetInfo(data); err != nil {
		log.Println(err)
	}
	fmt.Printf("width = %d, height = %d\n", width, height)

	// GetMetadata
	if metadata, err := webp.GetMetadata(data, "ICCP"); err != nil {
		fmt.Printf("Metadata: err = %v\n", err)
	} else {
		fmt.Printf("Metadata: %s\n", string(metadata))
	}

	// Decode webp
	m, err := webp.Decode(bytes.NewReader(data))
	if err != nil {
		log.Println(err)
	}

	// Encode lossless webp
	if err = webp.Encode(&buf, m, &webp.Options{Lossless: true}); err != nil {
		log.Println(err)
	}
	if err = ioutil.WriteFile("output.webp", buf.Bytes(), 0666); err != nil {
		log.Println(err)
	}
    
    fmt.Println("Save output.webp ok")
}
```

Decode and Encode as RGB format:

```Go
m, err := webp.DecodeRGB(data)
if err != nil {
	log.Fatal(err)
}

data, err := webp.EncodeRGB(m)
if err != nil {
	log.Fatal(err)
}
```

Performance and platform notes
==============================

### CPU baseline

- **x86-64**: the cgo build enables `-msse4.1` by default. The minimum
  supported CPU is therefore an Intel Nehalem (2008) or AMD Bulldozer (2011).
- **arm64**: libwebp's NEON DSP routines are used automatically. All
  optimizations except the x86 `-msse4.1` flag are architecture-neutral and
  apply to AWS Graviton (Graviton 1/2/3/4) as well as Apple Silicon.

### Optional Graviton tuning

To tune for a specific Graviton generation (not the default — pins the binary
to one CPU family):

```bash
CGO_CFLAGS="-O2 -mcpu=neoverse-n1" go build ./...   # Graviton 2
CGO_CFLAGS="-O2 -mcpu=neoverse-v1" go build ./...   # Graviton 3
CGO_CFLAGS="-O2 -mcpu=neoverse-v2" go build ./...   # Graviton 4
```

To benchmark on Graviton, ssh to the instance and run `bash bench/run_graviton.sh`.

### Zero-allocation decode API

For hot decode loops, reuse a destination buffer with the `*Into` variants:

```go
import "image"

dst := image.NewRGBA(image.Rect(0, 0, width, height))
for _, data := range frames {
    if err := webp.DecodeRGBAInto(data, dst); err != nil {
        return err
    }
    // ... use dst.Pix; do NOT keep a reference, it's reused next iteration ...
}
```

`DecodeRGBAInto`, `DecodeRGBInto`, and `DecodeGrayInto` decode directly into
the caller's buffer without allocating an intermediate copy. The destination
buffer must already have the correct dimensions matching the WebP image; otherwise
the function returns an error.


Give a Star! ⭐
===============

If you like project, please give it a star. Thanks!
