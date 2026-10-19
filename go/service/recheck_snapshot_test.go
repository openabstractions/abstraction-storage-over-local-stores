package service

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/openabstractions/abstraction-storage-over-local-stores/go/snapshot"
	content "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"
)

// A damage report is answered from the source's last observation: reports
// after the first listing walk no store again.
func TestRecheckUsesTheLastObservation(t *testing.T) {
	var takes atomic.Int32
	s := New(func() snapshot.Result { takes.Add(1); return snapshot.Result{} })
	s.Rehash = func(string, func(before, after string)) error { return nil }
	if _, err := s.Snapshot("", 10); err != nil {
		t.Fatal(err)
	}
	listed := takes.Load()
	digest := "sha256:" + strings.Repeat("a", 64)
	for range 3 {
		page, err := s.Recheck(digest, "")
		if err != nil || page.Outcome != content.SourcePageOutcomePage {
			t.Fatalf("recheck: %+v %v", page, err)
		}
	}
	if got := takes.Load(); got != listed {
		t.Fatalf("three reports took %d observations", got-listed)
	}
}
