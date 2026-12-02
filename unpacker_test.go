package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestUnpackFormats(t *testing.T) {
	for _, ext := range []string{"tar", "tar.gz", "gz", "zip"} {
		t.Run(ext, func(t *testing.T) {
			dir := t.TempDir()
			source := filepath.Join(dir, "sample."+ext)
			f, err := os.Create(source)
			if err != nil {
				t.Fatal(err)
			}
			name := "drawer/file"
			data := []byte("Workbench")
			switch ext {
			case "zip":
				z := zip.NewWriter(f)
				w, err := z.Create(name)
				if err != nil {
					t.Fatal(err)
				}
				w.Write(data)
				z.Close()
			case "gz":
				name = "sample"
				z := gzip.NewWriter(f)
				z.Write(data)
				z.Close()
			default:
				w := tar.NewWriter(f)
				var g *gzip.Writer
				if ext == "tar.gz" {
					g = gzip.NewWriter(f)
					w = tar.NewWriter(g)
				}
				if err := w.WriteHeader(&tar.Header{Name: name, Size: int64(len(data)), Mode: 0600}); err != nil {
					t.Fatal(err)
				}
				w.Write(data)
				w.Close()
				if g != nil {
					g.Close()
				}
			}
			f.Close()
			names, err := unpackArchive(source, "")
			if err != nil || len(names) != 1 || names[0] != name {
				t.Fatalf("preview %v: %v", names, err)
			}
			dest := t.TempDir()
			if _, err := unpackArchive(source, dest); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(dest, name))
			if err != nil || string(got) != string(data) {
				t.Fatalf("output %q: %v", got, err)
			}
		})
	}
}
