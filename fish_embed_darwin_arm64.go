//go:build darwin && arm64

package main

import _ "embed"

//go:embed vendor-fish/fish-darwin-arm64.gz
var embeddedFishGZ []byte
