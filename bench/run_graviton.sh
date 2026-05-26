#!/bin/bash
# Run on an AWS Graviton (arm64 Linux) instance to measure ARM gains.
# Usage: bash bench/run_graviton.sh
set -e
echo "host: $(uname -m) $(nproc) cpus"
go version
go test -run='^$' -bench=. -benchmem -count=10 | tee /tmp/webp-graviton.out
echo "saved: /tmp/webp-graviton.out"
