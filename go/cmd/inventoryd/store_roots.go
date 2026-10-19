package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	cas "github.com/openabstractions/abstraction-cas/go"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	configwire "github.com/openabstractions/abstraction-config/go/abstraction/config"
	configclient "github.com/openabstractions/abstraction-config/go/client"
	content "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"

	"github.com/openabstractions/abstraction-storage-over-local-stores/go/source"
)

const storeRootsKey = source.StoreRootsKey

// storeRootsConfig is the configuration inventoryd reads: config/reader@2
// Read and observer@2 ObserveKeys for storeRootsKey.
type storeRootsConfig interface {
	ReadTypedContext(context.Context, []string) (configwire.ReadResult, error)
	ObserveTypedKeysContext(context.Context, []string, string, int64) (configwire.ConfigObservationV2, error)
}

// storeRoots holds the configured store roots as last checked. record is the
// file in inventoryd's own state folder keeping each store folder's first
// accepted file key; state lists the folders a root may neither be inside
// nor contain; serves names the stores this inventoryd lists, and the
// setting's other stores belong to other providers.
type storeRoots struct {
	record string
	state  []string
	// stages is Setup's model stages folder, the one OA folder a root may
	// sit in.
	stages string
	serves map[string]bool
	// written is each store's folder in the configuration file Setup writes
	// with the setting; a root that differs is logged once through logf.
	written map[string]string
	logf    func(error)
	logged  map[string]string

	mu      sync.Mutex
	roots   []source.StoreRoot
	failure string
}

// apply checks values against the recorded file keys, records the keys of
// newly accepted stores and keeps the result for the next observation.
func (s *storeRoots) apply(ctx context.Context, values map[string]string) error {
	recorded := map[string]string{}
	if b, err := os.ReadFile(s.record); err == nil {
		if err := json.Unmarshal(b, &recorded); err != nil {
			recorded = map[string]string{}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("store root record: %w", err)
	}
	served := make(map[string]string, len(values))
	for store, folder := range values {
		if s.serves[store] {
			served[store] = folder
		}
	}
	before := maps.Clone(recorded)
	roots := source.CheckStoreRoots(ctx, served, s.state, s.stages, recorded)
	var err error
	if !maps.Equal(before, recorded) {
		err = writeRecord(s.record, recorded)
	}
	s.noteDifferences(roots)
	s.mu.Lock()
	s.roots, s.failure = roots, ""
	s.mu.Unlock()
	return err
}

// noteDifferences logs one line for each store whose folder differs from
// the one Setup wrote, once per folder.
func (s *storeRoots) noteDifferences(roots []source.StoreRoot) {
	if s.logf == nil {
		return
	}
	if s.logged == nil {
		s.logged = map[string]string{}
	}
	for _, root := range roots {
		want, ok := s.written[root.Store]
		if !ok || filepath.Clean(want) == filepath.Clean(root.Folder) || s.logged[root.Store] == root.Folder {
			continue
		}
		s.logged[root.Store] = root.Folder
		s.logf(fmt.Errorf("store %s folder %s differs from the folder Setup chose, %s", root.Store, root.Folder, want))
	}
}

// fail keeps the last checked roots and reports why the setting is unread.
func (s *storeRoots) fail(reason string) {
	s.mu.Lock()
	s.failure = reason
	s.mu.Unlock()
}

// storeRootRecordLimit bounds the store root record.
const storeRootRecordLimit = 1 << 20

func writeRecord(path string, recorded map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("store root record: %w", err)
	}
	b, err := json.Marshal(recorded)
	if err != nil {
		return err
	}
	if err := cas.ReplaceLimit(path, storeRootRecordLimit, b); err != nil {
		return fmt.Errorf("store root record: %w", err)
	}
	return nil
}

// snapshot returns the accepted roots as extra roots bound to their recorded
// file keys, and an error for each refused root and an unread setting.
func (s *storeRoots) snapshot() ([]source.ExtraRoot, []content.StoreError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var extra []source.ExtraRoot
	var errs []content.StoreError
	for _, root := range s.roots {
		if root.Refusal == "" {
			extra = append(extra, source.ExtraRoot{Store: root.Store, Path: root.Folder, ExpectedFileKey: root.FileKey})
			continue
		}
		errs = append(errs, content.StoreError{Kind: content.StoreErrorKindUnreadableConfiguration,
			Locator: root.Store, Detail: storeRootDetail(root.Refusal)})
	}
	if s.failure != "" {
		errs = append(errs, content.StoreError{Kind: content.StoreErrorKindUnreadableConfiguration,
			Locator: storeRootsKey, Detail: s.failure})
	}
	return extra, errs
}

func storeRootDetail(refusal source.StoreRootRefusal) string {
	switch refusal {
	case source.RootReplaced:
		return "the folder was replaced"
	case source.RootNotLocal:
		return "the folder is not a local folder"
	case source.RootLink:
		return "the folder path goes through a link"
	case source.RootInsideState:
		return "the folder is inside or holds OpenAbstractions' own folders"
	case source.RootVolatile:
		return "the folder's drive cannot keep its identity"
	default:
		return "the folder does not exist"
	}
}

// configuredRoots is an adapter that adds the configured store roots to the
// operator-named roots its inner adapter reads.
type configuredRoots struct {
	source.Adapter
	roots *storeRoots
}

// with lists each accepted root once. A store the configuration file also
// names takes the setting's folder and file key in place of the file's, and
// keeps the file's catalogue.
func (c configuredRoots) with(env source.Env) (source.Env, []content.StoreError) {
	extra, errs := c.roots.snapshot()
	roots := append([]source.ExtraRoot(nil), env.Config.ExtraRoots...)
	for _, root := range extra {
		i := slices.IndexFunc(roots, func(r source.ExtraRoot) bool { return r.Store == root.Store })
		if i < 0 {
			roots = append(roots, root)
			continue
		}
		roots[i].Path, roots[i].ExpectedFileKey = root.Path, root.ExpectedFileKey
	}
	env.Config.ExtraRoots = roots
	return env, errs
}

func (c configuredRoots) Discover(env source.Env) source.Discovery {
	env, errs := c.with(env)
	d := c.Adapter.Discover(env)
	d.Errors = append(d.Errors, errs...)
	return d
}

func (c configuredRoots) Observe(store content.Store, env source.Env) source.StoreObservation {
	env, _ = c.with(env)
	return c.Adapter.Observe(store, env)
}

// readStoreRoots reads the setting once and applies it.
func readStoreRoots(ctx context.Context, config storeRootsConfig, roots *storeRoots) error {
	result, err := config.ReadTypedContext(ctx, source.ConfigKeys())
	if err != nil {
		roots.fail("the store folder setting could not be read")
		return err
	}
	values, err := storeRootsValues(result)
	if err != nil {
		roots.fail("the store folder setting could not be read")
		return err
	}
	return roots.apply(ctx, values)
}

func storeRootsValues(result configwire.ReadResult) (map[string]string, error) {
	if result.Outcome != configwire.ReadOutcomeRead {
		return nil, fmt.Errorf("%s read answered %s", storeRootsKey, result.Outcome)
	}
	for _, refused := range result.Refused {
		if refused.Key == storeRootsKey {
			return nil, fmt.Errorf("%s read refused: %s", storeRootsKey, refused.Reason)
		}
	}
	for _, entry := range result.Entries {
		if entry.Key == storeRootsKey && entry.Value != nil && entry.Value.Kind == configwire.ValueKindTextMap {
			return entry.Value.TextMap, nil
		}
	}
	return map[string]string{}, nil
}

// storeRootsBackoff is the first pause after a failed observation: one
// observation's wait. It doubles while failures repeat, up to
// storeRootsBackoffMax, the time of storeRootsBackoffSteps observations.
var (
	storeRootsWait       = int64(configclient.ObserveKeysWait)
	storeRootsBackoff    = time.Duration(storeRootsWait) * time.Millisecond
	storeRootsBackoffMax = storeRootsBackoff * storeRootsBackoffSteps
)

const storeRootsBackoffSteps = 20

// watchStoreRoots follows the setting through observer@2 until ctx ends,
// applies each changed value for the next observation. A failure is
// logged when its text differs from the one before.
func watchStoreRoots(ctx context.Context, config storeRootsConfig, roots *storeRoots, logf func(error)) {
	cursor, logged := "", ""
	backoff := storeRootsBackoff
	fail := func(err error) bool {
		if text := err.Error(); text != logged {
			logged = text
			logf(err)
		}
		pause := backoff
		backoff = min(backoff*2, storeRootsBackoffMax)
		timer := time.NewTimer(pause)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return true
		}
	}
	for ctx.Err() == nil {
		observation, err := config.ObserveTypedKeysContext(ctx, source.ConfigKeys(), cursor, storeRootsWait)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if !fail(fmt.Errorf("%s watch failed: %w", storeRootsKey, err)) {
				return
			}
			continue
		}
		switch observation.Outcome {
		case configwire.ObservationOutcomeV2Unchanged:
			cursor = observation.Cursor
			continue
		case configwire.ObservationOutcomeV2Changed, configwire.ObservationOutcomeV2Gap:
		default:
			cursor = ""
			roots.fail("the store folder setting could not be read")
			if !fail(fmt.Errorf("%s watch answered %s", storeRootsKey, observation.Outcome)) {
				return
			}
			continue
		}
		cursor = observation.Cursor
		if observation.Snapshot == nil {
			continue
		}
		values, err := storeRootsValues(*observation.Snapshot)
		if err != nil {
			roots.fail("the store folder setting could not be read")
			if !fail(err) {
				return
			}
			continue
		}
		backoff, logged = storeRootsBackoff, ""
		if err := roots.apply(ctx, values); err != nil {
			logf(err)
		}
	}
}
