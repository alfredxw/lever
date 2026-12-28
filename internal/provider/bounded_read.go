package provider

import (
	"errors"
	"fmt"
	"io"
	"os"
)

const maxInlineMediaBytes = 64 << 20

var errFileTooLarge = errors.New("file exceeds inline read limit")

// readBoundedFile reads at most maxBytes from path without loading an unbounded
// file into memory if the file grows after an earlier stat check.
func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w (%d bytes limit)", errFileTooLarge, maxBytes)
	}
	return data, nil
}
