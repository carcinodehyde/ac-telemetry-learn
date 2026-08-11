//go:build !windows

package acsm

import "errors"

// ErrUnsupported is returned by Open off Windows. AC's shared memory is a
// Windows named section; from WSL2 or a Wine prefix it is not reachable at all,
// so the logger has to run on the same Windows session as the game.
var ErrUnsupported = errors.New("acsm: reading AC shared memory requires Windows (build with GOOS=windows)")

// A Reader holds open views of the three shared memory pages. This build cannot
// open any.
type Reader struct{}

// Open always fails on this platform.
func Open() (*Reader, error) { return nil, ErrUnsupported }

func (r *Reader) Static() Static                   { return Static{} }
func (r *Reader) Refresh()                         {}
func (r *Reader) Read() (Physics, Graphics, error) { return Physics{}, Graphics{}, ErrUnsupported }
func (r *Reader) Close() error                     { return nil }
