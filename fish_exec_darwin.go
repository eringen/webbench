//go:build darwin

package main

// materializeEmbeddedFish unpacks the embedded fish slice strictly into
// <projectRoot>/fish/.bin/fish without touching any host directories.
func materializeEmbeddedFish(fe *FishEnv) (string, error) {
	return unpackEmbeddedFishToProject(fe)
}
