//go:build !windows

package main

// enableANSI is a no-op: terminals here already interpret escape sequences.
func enableANSI() {}
