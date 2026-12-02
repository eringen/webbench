//go:build linux && amd64

package main

import _ "embed"

//go:embed vendor-fish/fish-linux-amd64.gz
var embeddedFishGZ []byte

const sysMemfdCreate = 319
