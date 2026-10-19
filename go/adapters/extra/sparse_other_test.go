//go:build !windows

package extra_test

import (
	"os"
	"testing"
)

// makeSparse extends a new file at path to size; the file systems tests run
// on keep the extension as a hole.
func makeSparse(t *testing.T, path string, size int64) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
}
