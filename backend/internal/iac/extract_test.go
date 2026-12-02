package iac

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func tarOf(t *testing.T, entries ...tar.Header) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, h := range entries {
		h := h
		body := []byte("data")
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(body))
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write(body)
		}
	}
	tw.Close()
	return &buf
}

func TestExtractTreeWritesStateFiles(t *testing.T) {
	dest := t.TempDir()
	err := extractTree(tarOf(t,
		tar.Header{Typeflag: tar.TypeReg, Name: "terraform.tfstate", Mode: 0o644},
		tar.Header{Typeflag: tar.TypeDir, Name: "terraform.tfstate.d/", Mode: 0o755},
		tar.Header{Typeflag: tar.TypeReg, Name: "terraform.tfstate.d/dev/terraform.tfstate", Mode: 0o644},
	), dest)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dest, "terraform.tfstate"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("state file: %v %v (want private to TowerCrane)", info, err)
	}
	if _, err := os.Stat(filepath.Join(dest, "terraform.tfstate.d", "dev", "terraform.tfstate")); err != nil {
		t.Fatal(err)
	}
}

func TestExtractTreeRefusesEscapesAndLinks(t *testing.T) {
	for name, h := range map[string]tar.Header{
		"path traversal": {Typeflag: tar.TypeReg, Name: "../../etc/evil", Mode: 0o644},
		"absolute path":  {Typeflag: tar.TypeReg, Name: "/../outside", Mode: 0o644},
		"symlink":        {Typeflag: tar.TypeSymlink, Name: "terraform.tfstate", Linkname: "/etc/passwd"},
	} {
		dest := t.TempDir()
		if err := extractTree(tarOf(t, h), dest); err == nil {
			t.Errorf("%s: want it refused", name)
		}
	}
}
