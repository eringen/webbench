//go:build linux

package main

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"syscall"
	"unsafe"
)

const mfdCloexec = 0x0001

var memfdKeepAlive *os.File

// materializeEmbeddedFish loads the embedded fish binary into an anonymous in-memory
// file descriptor via memfd_create (zero disk writes, zero host installation), falling
// back to <projectRoot>/fish/.bin/fish only if /proc is mounted noexec.
func materializeEmbeddedFish(fe *FishEnv) (string, error) {
	if memfdKeepAlive != nil {
		p := fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), memfdKeepAlive.Fd())
		if isRunnableFish(p) {
			return p, nil
		}
	}

	nameBytes := []byte("webbench-fish\x00")
	fd, _, errno := syscall.Syscall(sysMemfdCreate, uintptr(unsafe.Pointer(&nameBytes[0])), uintptr(mfdCloexec), 0)
	if errno == 0 {
		mf := os.NewFile(fd, "webbench-fish")
		gr, err := gzip.NewReader(bytes.NewReader(embeddedFishGZ))
		if err == nil {
			_, copyErr := io.Copy(mf, gr)
			_ = gr.Close()
			if copyErr == nil {
				procPath := fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), mf.Fd())
				if isRunnableFish(procPath) {
					memfdKeepAlive = mf
					return procPath, nil
				}
			}
		}
		_ = mf.Close()
	}

	return unpackEmbeddedFishToProject(fe)
}
