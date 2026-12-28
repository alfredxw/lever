package provider

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReadBoundedFileEnforcesLimit(t *testing.T) {
	dir := t.TempDir()
	smallPath := filepath.Join(dir, "small.bin")
	want := bytes.Repeat([]byte("a"), 128)
	if err := os.WriteFile(smallPath, want, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readBoundedFile(smallPath, 128)
	if err != nil {
		t.Fatalf("expected small file read to succeed: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("content mismatch")
	}

	largePath := filepath.Join(dir, "large.bin")
	if err := os.WriteFile(largePath, bytes.Repeat([]byte("b"), 129), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readBoundedFile(largePath, 128); !errors.Is(err, errFileTooLarge) {
		t.Fatalf("expected errFileTooLarge, got %v", err)
	}
}
