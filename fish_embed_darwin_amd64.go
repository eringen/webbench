//go:build darwin && amd64

package main

import _ "embed"

//go:embed vendor-fish/fish-darwin-amd64.gz
var embeddedFishGZ []byte
