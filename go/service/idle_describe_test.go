package service_test

import (
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/openabstractions/abstraction-storage-over-local-stores/go/adapters/extra"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/internal/fixture"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/service"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/snapshot"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/source"
)

// Readiness probes repeat Describe. After the first observation they answer
// from it and walk none of the 3,000 files; a demand Snapshot after a change
// observes again and sees the new file.
func TestReadinessDescribeDoesNotWalk(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "models")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 3000 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("m%04d-Q4_K_M.gguf", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env := fixture.Env(home, nil)
	env.Config.ExtraRoots = []source.ExtraRoot{{Store: "mine", Path: root}}
	var takes atomic.Int32
	src := service.New(func() snapshot.Result {
		takes.Add(1)
		return snapshot.Take(env, []source.Adapter{extra.New()})
	})
	if d, err := src.Describe(); err != nil || len(d.Stores) == 0 {
		t.Fatalf("first describe %+v %v", d, err)
	}
	first := takes.Load()
	for range 50 {
		if _, err := src.Describe(); err != nil {
			t.Fatal(err)
		}
	}
	if got := takes.Load(); got != first {
		t.Fatalf("50 readiness Describes ran %d takes", got-first)
	}
	if _, err := src.Snapshot("", 1); err != nil {
		t.Fatal(err)
	}
	if takes.Load() == first {
		t.Fatal("demand Snapshot did not observe")
	}
}
