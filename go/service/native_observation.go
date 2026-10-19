package service

import (
	"context"
	"maps"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openabstractions/abstraction-identity/fileid"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/snapshot"
	content "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"
	watch "github.com/openabstractions/abstraction-watch/go"
)

// WatchFixedRoots waits up to the source's ordinary observation budget for
// its initial native baseline. take arms each directory before listing it.
// Call the returned function to stop and join the native observers.
func (s *Source) WatchFixedRoots(ctx context.Context, roots []string, take func(beforeListing func(string)) snapshot.Result) func() {
	return s.startNative(ctx, func(ctx context.Context, started *nativeStartup) {
		s.watchFixedRoots(ctx, roots, take, started)
	})
}

const (
	startupPending uint32 = iota
	startupCommitted
	startupExpired
)

type nativeStartup struct {
	decision atomic.Uint32
	deadline time.Time
	ready    chan struct{}
	once     sync.Once
}

func (n *nativeStartup) finish() {
	n.once.Do(func() { close(n.ready) })
}

func (s *Source) startNative(ctx context.Context, run func(context.Context, *nativeStartup)) func() {
	ctx, cancel := context.WithCancel(ctx)
	started := &nativeStartup{deadline: time.Now().Add(s.takeWait()), ready: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer started.finish()
		run(ctx, started)
	}()
	timer := time.NewTimer(time.Until(started.deadline))
	defer timer.Stop()
	select {
	case <-started.ready:
	case <-timer.C:
		// Expiration does not take Source.mu or wait for the worker. A
		// committing worker must win the same fence before publication.
		if started.decision.CompareAndSwap(startupPending, startupExpired) {
			cancel()
		}
	case <-ctx.Done():
		started.decision.CompareAndSwap(startupPending, startupExpired)
	}
	return func() {
		cancel()
		<-done
	}
}

func (s *Source) watchFixedRoots(ctx context.Context, roots []string, take func(func(string)) snapshot.Result, started *nativeStartup) {
	// kqueue needs file-level coverage for in-place writes. This tree
	// adapter supplies directory subscriptions and reports none there.
	if watch.DirsPlatformAPI != "ReadDirectoryChangesW" && watch.DirsPlatformAPI != "inotify" {
		return
	}
	expected := map[string]int{}
	for _, root := range roots {
		if !filepath.IsAbs(root) {
			return
		}
		expected[filepath.Clean(root)]++
	}
	if len(expected) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	owner := &nativeDirectories{
		ctx: ctx, cancel: cancel, signals: make(chan struct{}, 1),
		sources: map[string]watchedDirectory{}, retire: s.retireNative,
	}
	defer owner.close()
	locations := make([]string, 0, len(expected))
	initial := make(map[string]fileid.FileID, len(expected))
	options := fileid.Options{Links: fileid.RefuseLinks}
	for root := range expected {
		id, err := fileid.Resolve(ctx, fileid.Self, root, options)
		if err != nil || !id.IsDir() {
			return
		}
		initial[root] = id
		locations = append(locations, id.Path())
	}
	guard, err := watch.NewNativePathGuard(locations)
	if err != nil {
		return
	}
	owner.guard = guard
	owner.workers.Add(1)
	go owner.follow(guard)
	for root := range expected {
		owner.arm(root)
		id, err := fileid.Resolve(ctx, fileid.Self, root, options)
		if err != nil || !initial[root].Equal(id) {
			return
		}
	}
	s.runNative(ctx, owner.signals, func() snapshot.Result {
		return take(owner.arm)
	}, func(r snapshot.Result) bool {
		return fixedRootCoverage(expected, r.Page.Stores)
	}, stateOf, started)
}

func fixedRootCoverage(expected map[string]int, stores []content.Store) bool {
	reported := make(map[string]int, len(expected))
	for _, st := range stores {
		if !st.Present || st.Placement != content.PlacementLocal {
			return false
		}
		for _, err := range st.Errors {
			if err.Kind == content.StoreErrorKindUnreadableTree {
				return false
			}
		}
		reported[filepath.Clean(st.Locator)]++
	}
	return len(expected) > 0 && maps.Equal(expected, reported)
}

func (s *Source) observeMechanism() watch.Mechanism {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.native {
		return watch.Native
	}
	return watch.None
}

func (s *Source) runNative(ctx context.Context, changes <-chan struct{}, take func() snapshot.Result, covers func(snapshot.Result) bool, prepare func(snapshot.Result) map[string]entry, started *nativeStartup) {
	defer s.retireNative()
	for {
		r, ok := s.takeAfterSignal(ctx, take)
		if !ok || !covers(r) {
			return
		}
		prepared := prepare(r)
		if !s.publishNative(ctx, prepared, started) {
			return
		}
		if started != nil {
			started.finish()
			started = nil
		}
		select {
		case <-ctx.Done():
			return
		case _, ok := <-changes:
			if !ok {
				return
			}
		}
	}
}

func (s *Source) publishNative(ctx context.Context, prepared map[string]entry, started *nativeStartup) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return false
	}
	if !s.native {
		if started != nil && (!time.Now().Before(started.deadline) ||
			!started.decision.CompareAndSwap(startupPending, startupCommitted)) {
			return false
		}
		s.cursorGeneration++
		s.state, s.sequence, s.journal = prepared, 0, nil
		s.native = true
		s.observe.Advance()
		return true
	}
	before := s.sequence
	s.syncLocked(prepared)
	if before != s.sequence {
		s.observe.Advance()
	}
	return true
}

func (s *Source) retireNative() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.native {
		s.native = false
		s.cursorGeneration++
		s.observe.Advance()
	}
}

type watchedDirectory struct {
	id     fileid.FileID
	source *watch.DirSource
}

type nativeDirectories struct {
	ctx     context.Context
	cancel  context.CancelFunc
	signals chan struct{}
	retire  func()
	guard   *watch.DirSource

	mu      sync.Mutex
	sources map[string]watchedDirectory
	workers sync.WaitGroup
}

func (d *nativeDirectories) arm(path string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ctx.Err() != nil {
		return
	}
	options := fileid.Options{Links: fileid.RefuseLinks}
	id, err := fileid.Resolve(d.ctx, fileid.Self, path, options)
	if err != nil {
		d.stale()
		return
	}
	if existing, ok := d.sources[path]; ok {
		if !existing.id.Equal(id) {
			d.stale()
		}
		return
	}
	// A batch DirSource can succeed with only some paths armed. One
	// directory per source makes the coverage check exact.
	source, err := watch.NewDirSource([]string{path}, nil, watch.DefaultEvery)
	if err != nil {
		d.stale()
		return
	}
	bound, err := fileid.Resolve(d.ctx, fileid.Self, path, options)
	if source.Mechanism() != watch.Native || err != nil || !bound.Equal(id) {
		source.Close()
		d.stale()
		return
	}
	d.sources[path] = watchedDirectory{id: id, source: source}
	d.workers.Add(1)
	go d.follow(source)
}

func (d *nativeDirectories) follow(source *watch.DirSource) {
	defer d.workers.Done()
	for {
		select {
		case <-d.ctx.Done():
			return
		case _, ok := <-source.Changes():
			if !ok {
				d.stale()
				return
			}
			select {
			case d.signals <- struct{}{}:
			default:
			}
		}
	}
}

func (d *nativeDirectories) stale() {
	d.cancel()
	d.retire()
}

func (d *nativeDirectories) close() {
	d.cancel()
	if d.guard != nil {
		d.guard.Close()
	}
	d.mu.Lock()
	for _, watched := range d.sources {
		watched.source.Close()
	}
	d.mu.Unlock()
	d.workers.Wait()
}
