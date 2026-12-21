//go:build windows

package main

// diskFree is only shown by the headless engine (Linux); unknown on Windows.
func diskFree(string) int64 { return -1 }
