#!/bin/sh
# Test and build g8x-vowifi outside the package. usage: devtools/vowifi/build.sh IMS_GO_CHECKOUT OUT
# ims-go: git clone --branch v0.1.4 https://github.com/damonto/ims-go (GPL-3.0). The -I flag selects musl's loader.
set -e
here=$(cd "$(dirname "$0")/../../unit/vowifi" && pwd); out=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
mkdir -p "$1/g8x-vowifi" && cp "$here"/bridge/*.go "$1/g8x-vowifi/"
cd "$1" && go test ./g8x-vowifi
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w -I /lib/ld-musl-aarch64.so.1" -o "$out" ./g8x-vowifi
