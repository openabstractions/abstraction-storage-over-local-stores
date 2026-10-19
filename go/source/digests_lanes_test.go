package source

import (
	"os"
	"path/filepath"
	"testing"
)

// TestARequestedHashDoesNotWaitBehindAListedOne: a listing has queued a
// large file whose hash is still running; a file a load asks for through
// Request is hashed and recorded meanwhile.
func TestARequestedHashDoesNotWaitBehindAListedOne(t *testing.T) {
	dir := t.TempDir()
	large, asked := filepath.Join(dir, "large.gguf"), filepath.Join(dir, "asked.gguf")
	write(t, large, []byte("large bytes"))
	write(t, asked, []byte("asked bytes"))
	held, release := make(chan struct{}), make(chan struct{})
	saved := hashOne
	hashOne = func(key digestEntry) (string, error) {
		if key.Path == large {
			close(held)
			<-release
		}
		return hashFile(key)
	}
	d := NewDigests("")
	t.Cleanup(func() { close(release); d.Wait(); hashOne = saved })
	stat := func(path string) os.FileInfo {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	li := stat(large)
	if _, err := d.SHA256(large, li.Size(), li.ModTime()); err != ErrPending {
		t.Fatalf("the listed file: %v", err)
	}
	<-held
	ai := stat(asked)
	if err := d.Request(asked, ai.Size(), ai.ModTime()); err != nil {
		t.Fatal(err)
	}
	for {
		if _, ok := d.Recorded(asked, ai.Size(), ai.ModTime()); ok {
			return
		}
		d.mu.Lock()
		running := d.working[laneOf(true)]
		d.mu.Unlock()
		if !running {
			if _, ok := d.Recorded(asked, ai.Size(), ai.ModTime()); ok {
				return
			}
			t.Fatal("the asked file waits behind the listed file's hash")
		}
		select {
		case <-t.Context().Done():
			t.Fatal("the asked file was never recorded")
		default:
		}
	}
}
