package source

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// A store with many files no record answers queues them for background
// hashes; a request for one new file is the next file read, and every file
// still gets its hash.
func TestARequestedHashGoesBeforeAStoresBackgroundHashes(t *testing.T) {
	dir := t.TempDir()
	d := NewDigests(filepath.Join(dir, "record", "digests.json"))
	// The worker counts as running, so the queue holds still until the
	// test runs it.
	d.working = [2]bool{true, true}
	stat := func(path string) os.FileInfo {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	var store []string
	for i := range 32 {
		path := filepath.Join(dir, fmt.Sprintf("store-%02d.gguf", i))
		if err := os.WriteFile(path, []byte(path), 0o600); err != nil {
			t.Fatal(err)
		}
		store = append(store, path)
		info := stat(path)
		if _, err := d.SHA256(path, info.Size(), info.ModTime()); err != ErrPending {
			t.Fatalf("background hash of %s: %v", path, err)
		}
	}
	fresh := filepath.Join(dir, "new.gguf")
	if err := os.WriteFile(fresh, []byte("a new model"), 0o600); err != nil {
		t.Fatal(err)
	}
	info := stat(fresh)
	if err := d.Request(fresh, info.Size(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	// A request for a file the background queue already holds moves it ahead.
	moved := store[20]
	movedInfo := stat(moved)
	if err := d.Request(moved, movedInfo.Size(), movedInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	first, _ := d.nextLocked(true)
	second, _ := d.nextLocked(true)
	d.waiting = append([]digestEntry{first, second}, d.waiting...)
	backlog := len(d.queue)
	d.mu.Unlock()
	if first.Path != fresh || second.Path != moved {
		t.Fatalf("the next files read are %s and %s, want %s and %s", first.Path, second.Path, fresh, moved)
	}
	if backlog != len(store)-1 {
		t.Fatalf("the background queue holds %d files, want %d", backlog, len(store)-1)
	}
	d.work(true)
	d.work(false)
	for _, path := range append(store, fresh) {
		info := stat(path)
		if _, ok := d.Recorded(path, info.Size(), info.ModTime()); !ok {
			t.Fatalf("%s has no hash after the worker ran", path)
		}
	}
}
