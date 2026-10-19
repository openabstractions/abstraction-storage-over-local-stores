package source

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Two processes keep one digest record. A write of one that lands while the
// other is about to write keeps both entries.
func TestDigestRecordTwoWritersKeepBothEntries(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first.gguf")
	second := filepath.Join(dir, "second.gguf")
	write(t, first, []byte("first model"))
	write(t, second, []byte("second model"))
	record := filepath.Join(dir, "cache", "inventoryd", "digests.json")
	a := NewDigests(record)
	b := NewDigests(record)
	stat := func(p string) os.FileInfo {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	sf, ss := stat(first), stat(second)
	old := recordWriting
	var once sync.Once
	recordWriting = func(d *Digests) {
		if d != a {
			return
		}
		once.Do(func() {
			if err := b.Request(second, ss.Size(), ss.ModTime()); err != nil {
				t.Error(err)
			}
			b.Wait()
		})
	}
	t.Cleanup(func() { recordWriting = old })
	if err := a.Request(first, sf.Size(), sf.ModTime()); err != nil {
		t.Fatal(err)
	}
	a.Wait()
	fresh := NewDigestReader(record)
	if _, ok := fresh.Recorded(first, sf.Size(), sf.ModTime()); !ok {
		t.Error("the first writer's entry is lost")
	}
	if _, ok := fresh.Recorded(second, ss.Size(), ss.ModTime()); !ok {
		t.Error("the second writer's entry is lost")
	}
}
