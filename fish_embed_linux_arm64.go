//go:build linux && arm64

package main

import _ "embed"

//go:embed vendor-fish/fish-linux-arm64.gz
var embeddedFishGZ []byte

const sysMemfdCreate = 279
