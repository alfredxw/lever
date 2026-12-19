//go:build !windows

package main

import (
	"errors"
	"io"
)

func desktopInput(io.Reader) error { return errors.New("desktop input pipe requires Windows") }
