package main

import (
	"os"
	"testing"

	"github.com/openabstractions/abstraction-storage-over-local-stores/go/internal/personfolders"
)

// TestMain runs this package's tests with the person's per-user folders
// inside a temporary folder (personfolders.Main). The isolated serve child
// receives its own fixture home and endpoint explicitly.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "inventoryd-picture-fixture" {
		os.Exit(run(os.Args[2:], os.Stdout, os.Stderr, noEnv))
	}
	os.Exit(personfolders.Main(m))
}
