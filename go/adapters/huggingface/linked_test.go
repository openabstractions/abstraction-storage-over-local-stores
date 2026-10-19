package huggingface_test

import (
	"testing"

	"github.com/openabstractions/abstraction-storage-over-local-stores/go/adapters/huggingface"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/source"
	content "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"
)

// plainAdapter is a store adapter whose layout places no links.
type plainAdapter struct{}

func (plainAdapter) Program() string                      { return "plain-fixture" }
func (plainAdapter) Discover(source.Env) source.Discovery { return source.Discovery{} }
func (plainAdapter) Observe(content.Store, source.Env) source.StoreObservation {
	return source.StoreObservation{}
}

// A reader finds a store's link layout through the store's own adapter, by
// its program: the Hugging Face adapter declares one, and an adapter
// without links has none.
func TestLinkedLayoutComesFromTheStoreAdapter(t *testing.T) {
	adapters := []source.Adapter{plainAdapter{}, huggingface.New()}
	if _, ok := source.LinkedLayoutOf(adapters, huggingface.New().Program()); !ok {
		t.Fatal("the Hugging Face adapter declares no link layout")
	}
	if layout, ok := source.LinkedLayoutOf(adapters, "plain-fixture"); ok || layout != nil {
		t.Fatalf("an adapter without links has a layout: %v", layout)
	}
	if _, ok := source.LinkedLayoutOf(adapters, "absent"); ok {
		t.Fatal("an absent program has a layout")
	}
}
