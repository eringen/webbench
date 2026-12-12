package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// O_NONBLOCK prevents a FIFO from hanging the server, including when a path is
// swapped between validation and open. Validate the opened descriptor itself.
func openRegularFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if err := requireRegularFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func requireRegularFile(f *os.File) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("only regular files are supported")
	}
	return nil
}

func readRegularFile(path string, limit int64) ([]byte, error) {
	f, err := openRegularFile(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file exceeds %d byte limit", limit)
	}
	return data, nil
}

// Preserve existing permissions and symlink/hardlink editing semantics, but
// validate the descriptor before truncating. New files are private by default.
func writeRegularFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := requireRegularFile(f); err != nil {
		return err
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Close()
}

// Generated metadata uses a unique sibling so a preexisting .tmp symlink cannot
// redirect writes. Rename publishes a complete file and leaves no partial data.
func writeMetadataFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".wb-metadata-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Chmod(mode); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
