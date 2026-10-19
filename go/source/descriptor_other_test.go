//go:build !windows

package source

import (
	"os"
	"testing"
)

func renameHeaderFixture(t *testing.T, from, to string, onRetry func(error)) error {
	t.Helper()
	return os.Rename(from, to)
}
