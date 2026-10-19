package source

import (
	"errors"
	"path/filepath"
	"testing"
)

// Repeated reports of one file keep one waiter and one entry on the queue
// of waited files, and a file whose hash failed at its current stamp is not
// read again for a report.
func TestRecheckKeepsOneWaiterAndSkipsAFailedStamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "weights")
	write(t, path, []byte("bytes"))
	d := NewDigests("")
	d.mu.Lock()
	d.working = [2]bool{true, true}
	d.mu.Unlock()
	for range 3 {
		if err := d.Recheck(path, func(before, after string) {}); err != nil {
			t.Fatal(err)
		}
	}
	d.mu.Lock()
	waiters, queued := len(d.rechecks[path]), len(d.waiting)
	key := d.waiting[0]
	d.waiting, d.queued, d.rechecks = nil, map[string]bool{}, nil
	d.failed[path] = digestFailure{key: key, err: errors.New("the read failed")}
	d.mu.Unlock()
	if waiters != 1 || queued != 1 {
		t.Fatalf("three reports left %d waiters and %d queued hashes", waiters, queued)
	}
	answered := make(chan string, 1)
	if err := d.Recheck(path, func(_, after string) { answered <- after }); err != nil {
		t.Fatal(err)
	}
	if after := <-answered; after != "" {
		t.Fatalf("a failed stamp answered %q", after)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.waiting) != 0 || len(d.queue) != 0 {
		t.Fatal("a file whose hash failed at this stamp was queued again")
	}
}
