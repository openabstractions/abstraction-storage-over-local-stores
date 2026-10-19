package source

import (
	"os"
	"path/filepath"
	"testing"
)

// A record file that no longer parses is rewritten with every entry this
// process holds, so one damaged write does not send every file to be hashed
// again.
func TestDigestRecordBrokenFileKeepsHeldEntries(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first.gguf")
	second := filepath.Join(dir, "second.gguf")
	write(t, first, []byte("first model"))
	write(t, second, []byte("second model"))
	record := filepath.Join(dir, "cache", "inventoryd", "digests.json")
	d := NewDigests(record)
	sf, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	ss, err := os.Stat(second)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Request(first, sf.Size(), sf.ModTime()); err != nil {
		t.Fatal(err)
	}
	d.Wait()
	if err := os.WriteFile(record, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.Request(second, ss.Size(), ss.ModTime()); err != nil {
		t.Fatal(err)
	}
	d.Wait()
	fresh := NewDigestReader(record)
	if _, ok := fresh.Recorded(first, sf.Size(), sf.ModTime()); !ok {
		t.Error("the entry held before the record broke is lost")
	}
	if _, ok := fresh.Recorded(second, ss.Size(), ss.ModTime()); !ok {
		t.Error("the new entry is not recorded")
	}
}
