//go:build windows

package source

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openabstractions/abstraction-identity/go/testwait"
	"golang.org/x/sys/windows"
)

func TestHeaderReplacementAfterExternalReaderCloses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "weights.gguf")
	replacement := filepath.Join(dir, "next.gguf")
	write(t, path, header("llama", "Tiny", "135M", "", 18))
	env := Env{Headers: NewHeaders()}
	if got, ok := env.Header(path); !ok || got.Architecture != "llama" {
		t.Fatal(got, ok)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	write(t, replacement, header("gemma", "Tiny", "135M", "", 18))
	if err := os.Chtimes(replacement, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	next, err := os.Stat(replacement)
	if err != nil {
		t.Fatal(err)
	}
	if next.Size() != before.Size() || !next.ModTime().Equal(before.ModTime()) {
		t.Fatal("replacement must have the same size and modification time")
	}

	// os.Open shares reading and writing on Windows, and denies deletion.
	held, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if held != nil {
			if err := held.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	heldIdentity, err := held.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := env.Header(path); !ok || got.Architecture != "llama" {
		t.Fatal(got, ok)
	}

	// Replacing after the external reader closes also requires Header's reader
	// to have closed before returning, including its cache-hit path above.
	refusalsWhileHeld := 0
	if err := renameHeaderFixture(t, replacement, path, func(err error) {
		if held == nil {
			return
		}
		refusalsWhileHeld++
		t.Logf("controlled external-reader rename refusal: %v", err)
		if refusalsWhileHeld == 1 {
			return
		}
		if err := held.Close(); err != nil {
			t.Fatal(err)
		}
		held = nil
	}); err != nil {
		t.Fatal(err)
	}
	if refusalsWhileHeld < 2 {
		t.Fatal("replacement and its retry must be refused while the external reader is held")
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(heldIdentity, after) || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("replacement must be a new file with the same size and modification time")
	}
	if got, ok := env.Header(path); !ok || got.Architecture != "gemma" {
		t.Fatal(got, ok)
	}
}

// renameHeaderFixture retries the fixture's own rename on Windows sharing
// refusals, following identity/fileid's renameAroundScanners test pattern.
// A reader retained by Header would keep refusing across every attempt.
func renameHeaderFixture(t *testing.T, from, to string, onRetry func(error)) error {
	t.Helper()
	deadline := testwait.Deadline(t)
	if d, ok := t.Deadline(); ok && d.Add(-time.Second).Before(deadline) {
		deadline = d.Add(-time.Second)
	}
	for wait := 10 * time.Millisecond; ; wait = min(2*wait, 250*time.Millisecond) {
		err := os.Rename(from, to)
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
			time.Now().Add(wait).After(deadline) {
			return err
		}
		if onRetry != nil {
			onRetry(err)
		}
		time.Sleep(wait)
	}
}
