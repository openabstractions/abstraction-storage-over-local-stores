package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	configwire "github.com/openabstractions/abstraction-config/go/abstraction/config"
	content "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"

	extraadapter "github.com/openabstractions/abstraction-storage-over-local-stores/go/adapters/extra"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/internal/fixture"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/snapshot"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/source"
)

type storeRootsReader struct{ values map[string]string }

func (r storeRootsReader) ReadTypedContext(_ context.Context, names []string) (configwire.ReadResult, error) {
	return configwire.ReadResult{Outcome: configwire.ReadOutcomeRead, Entries: []configwire.Entry{{Key: storeRootsKey,
		Value: &configwire.Value{Kind: configwire.ValueKindTextMap, TextMap: r.values}}}}, nil
}

func (storeRootsReader) ObserveTypedKeysContext(ctx context.Context, _ []string, cursor string, _ int64) (configwire.ConfigObservationV2, error) {
	<-ctx.Done()
	return configwire.ConfigObservationV2{}, ctx.Err()
}

// TestConfiguredStoreRootsListAndRefuseReplacedFolder reads
// storage.local_store_roots, lists the configured folder as a store, keeps
// its file key in inventoryd's state, and reports a replaced folder as an
// unreadable configuration.
func TestConfiguredStoreRootsListAndRefuseReplacedFolder(t *testing.T) {
	ctx := t.Context()
	home, state, root := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "models")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.gguf"), []byte("weights"), 0o600); err != nil {
		t.Fatal(err)
	}
	roots := &storeRoots{record: filepath.Join(state, "store-roots.json"), state: []string{state}, serves: map[string]bool{"tank": true}}
	config := storeRootsReader{values: map[string]string{"tank": root}}
	if err := readStoreRoots(ctx, config, roots); err != nil {
		t.Fatal(err)
	}
	env := fixture.Env(home, nil)
	env.IgnoreEnvironmentRoots = true
	adapters := []source.Adapter{configuredRoots{Adapter: extraadapter.New(), roots: roots}}
	r := snapshot.Take(env, adapters)
	found := false
	for _, store := range r.Page.Stores {
		if store.Name == "tank" && len(store.Errors) == 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("configured store not listed: %+v", r.Page.Stores)
	}
	var recorded map[string]string
	b, err := os.ReadFile(roots.record)
	if err != nil || json.Unmarshal(b, &recorded) != nil || recorded[source.RecordedRootKey("tank", root)] == "" {
		t.Fatalf("recorded keys %s: %v", b, err)
	}

	if err := os.Rename(root, root+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := readStoreRoots(ctx, config, roots); err != nil {
		t.Fatal(err)
	}
	r = snapshot.Take(env, adapters)
	for _, store := range r.Page.Stores {
		if store.Name == "tank" && len(store.Errors) == 0 {
			t.Fatalf("replaced folder was read: %+v", store)
		}
	}
	d := adapters[0].Discover(env)
	refused := false
	for _, e := range d.Errors {
		refused = refused || (e.Kind == content.StoreErrorKindUnreadableConfiguration && e.Locator == "tank" && e.Detail == "the folder was replaced")
	}
	if !refused {
		t.Fatalf("replaced folder not reported: %+v", d.Errors)
	}
}

// TestConfiguredStoreRootsReviewFindings covers the store root checks a
// security review asked for: a folder holding OA's state is refused, another
// provider's store is not listed, a newly chosen folder is accepted, and a
// store the configuration file also names is listed once at the setting's
// folder.
func TestConfiguredStoreRootsReviewFindings(t *testing.T) {
	ctx := t.Context()
	home, parent := t.TempDir(), t.TempDir()
	state := filepath.Join(parent, "OpenAbstractions")
	first, second := filepath.Join(t.TempDir(), "first"), filepath.Join(t.TempDir(), "second")
	for _, dir := range []string{state, first, second} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	roots := &storeRoots{record: filepath.Join(state, "store-roots.json"), state: []string{state},
		serves: map[string]bool{"tank": true, "holder": true}}
	values := map[string]string{"tank": first, "holder": parent, "elsewhere": second}
	if err := readStoreRoots(ctx, storeRootsReader{values: values}, roots); err != nil {
		t.Fatal(err)
	}
	extra, errs := roots.snapshot()
	if len(extra) != 1 || extra[0].Store != "tank" {
		t.Fatalf("accepted roots %+v", extra)
	}
	if len(errs) != 1 || errs[0].Locator != "holder" || errs[0].Detail != storeRootDetail(source.RootInsideState) {
		t.Fatalf("a folder holding OA's state was not refused alone: %+v", errs)
	}

	values["tank"] = second
	if err := readStoreRoots(ctx, storeRootsReader{values: values}, roots); err != nil {
		t.Fatal(err)
	}
	if extra, _ = roots.snapshot(); len(extra) != 1 || extra[0].Path != second {
		t.Fatalf("a newly chosen folder was refused: %+v", extra)
	}

	env := fixture.Env(home, nil)
	env.IgnoreEnvironmentRoots = true
	env.Config.ExtraRoots = []source.ExtraRoot{{Store: "tank", Path: first}}
	listed := 0
	for _, store := range snapshot.Take(env, []source.Adapter{configuredRoots{Adapter: extraadapter.New(), roots: roots}}).Page.Stores {
		if store.Name == "tank" {
			listed++
			if store.Locator != second {
				t.Fatalf("store listed at the file's folder: %+v", store)
			}
		}
	}
	if listed != 1 {
		t.Fatalf("store listed %d times", listed)
	}
}

// TestStoreRootDifferingFromSetupIsLoggedOnce logs one line when the
// setting's folder differs from the one Setup wrote.
func TestStoreRootDifferingFromSetupIsLoggedOnce(t *testing.T) {
	state, chosen, other := t.TempDir(), t.TempDir(), t.TempDir()
	var lines []error
	roots := &storeRoots{record: filepath.Join(state, "store-roots.json"), state: []string{state},
		serves: map[string]bool{"tank": true}, written: map[string]string{"tank": chosen},
		logf: func(err error) { lines = append(lines, err) }}
	for _, folder := range []string{chosen, other, other} {
		if err := readStoreRoots(t.Context(), storeRootsReader{values: map[string]string{"tank": folder}}, roots); err != nil {
			t.Fatal(err)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("log lines %v", lines)
	}
}
