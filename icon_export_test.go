package main

import (
	"os"
	"testing"
)

// KJ_ICON=path go test -run TestExportIcon writes the app icon as a .ico file (used by the build).
func TestExportIcon(t *testing.T) {
	p := os.Getenv("KJ_ICON")
	if p == "" {
		t.Skip()
	}
	if err := os.WriteFile(p, iconFile(), 0o644); err != nil {
		t.Fatal(err)
	}
}
