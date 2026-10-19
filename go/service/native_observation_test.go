package service

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openabstractions/abstraction-storage-over-local-stores/go/adapters/extra"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/internal/fixture"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/snapshot"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/source"
	content "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"
	watch "github.com/openabstractions/abstraction-watch/go"
)

// StartTestObservation gives the contract fixture an explicit signal for
// each change. Native filesystem coverage is tested separately below.
func (s *Source) StartTestObservation(t *testing.T) func() {
	t.Helper()
	signals := make(chan struct{}, 1)
	startObservation(t, s, func(ctx context.Context) {
		s.runNative(ctx, signals, s.take, func(snapshot.Result) bool { return true }, stateOf, nil)
	})
	return func() { signals <- struct{}{} }
}

func startObservation(t *testing.T, s *Source, run func(context.Context)) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	// The first walk arms the watch. Each wait is at most the gate's
	// longest, and the last ends at the test's wait deadline.
	deadline := fixture.WaitDeadline(t)
	for {
		outcome, err := s.observe.Wait(ctx, min(time.Until(deadline), watch.MaxWait), watch.Probe{
			Read:    func() (bool, error) { return s.observeMechanism() == watch.Native, nil },
			Recheck: func() error { return nil },
		})
		if err == nil && outcome == watch.Answered {
			return
		}
		if err != nil || outcome != watch.Unchanged || !time.Now().Before(deadline) {
			t.Fatalf("watch never armed: %v %v", outcome, err)
		}
	}
}

func TestObserveIdleReadsOnlyJournalAndSnapshotReadsNow(t *testing.T) {
	var calls atomic.Int64
	var changed atomic.Bool
	root := t.TempDir()
	s := New(func() snapshot.Result {
		calls.Add(1)
		r := snapshot.Result{}
		if changed.Load() {
			r.Page.Stores = []content.Store{{Name: "fresh", Locator: root, Rule: "fixture", Present: true, Placement: content.PlacementLocal, Errors: []content.StoreError{}}}
		}
		return r
	})
	signal := s.StartTestObservation(t)
	start, err := s.Observe("", 4, 0)
	if err != nil || start.Outcome != content.SourcePageOutcomePage || start.Cursor == "" {
		t.Fatalf("start: %+v %v", start, err)
	}
	changed.Store(true)
	idle, err := s.Observe(start.Cursor, 4, int64(time.Second/time.Millisecond))
	if err != nil || idle.Outcome != content.SourcePageOutcomePage || len(idle.Changes) != 0 || calls.Load() != 1 {
		t.Fatalf("quiet wait walked the source: %d calls, %+v %v", calls.Load(), idle, err)
	}
	fresh, err := s.Snapshot("", 4)
	if err != nil || fresh.Outcome != content.SourcePageOutcomePage || len(fresh.Stores) != 1 || fresh.Cursor != start.Cursor || calls.Load() != 2 {
		t.Fatalf("snapshot did not read now with the original journal cursor: %d calls, %+v %v", calls.Load(), fresh, err)
	}
	idle, err = s.Observe(start.Cursor, 4, 0)
	if err != nil || len(idle.Changes) != 0 || calls.Load() != 2 {
		t.Fatalf("on-demand read altered the journal: %d calls, %+v %v", calls.Load(), idle, err)
	}
	signal()
	updated, err := s.Observe(start.Cursor, 4, MaxWaitMs)
	if err != nil || len(updated.Changes) != 1 || updated.Changes[0].Kind != content.SourceChangeKindStoreChanged || calls.Load() != 3 {
		t.Fatalf("signal did not perform exactly one walk: %d calls, %+v %v", calls.Load(), updated, err)
	}
}

func TestFixedRootCoverageRefusesMissingAndUnexpectedStores(t *testing.T) {
	root := t.TempDir()
	record := content.Store{Name: "fixed", Locator: root, Present: true, Placement: content.PlacementLocal}
	expected := map[string]int{root: 1}
	if !fixedRootCoverage(expected, []content.Store{record}) {
		t.Fatal("covered directory refused")
	}
	if fixedRootCoverage(expected, nil) || fixedRootCoverage(nil, nil) || fixedRootCoverage(expected, []content.Store{record, record}) {
		t.Fatal("wrong roster accepted")
	}
	record.Present = false
	if fixedRootCoverage(expected, []content.Store{record}) {
		t.Fatal("missing directory accepted")
	}
	record.Present = true
	record.Errors = []content.StoreError{{Kind: content.StoreErrorKindUnreadableTree}}
	if fixedRootCoverage(expected, []content.Store{record}) {
		t.Fatal("unreadable directory accepted")
	}
}

func TestObserveRetiresClosedSourceWithoutAnotherWalk(t *testing.T) {
	var calls atomic.Int64
	s := New(func() snapshot.Result {
		calls.Add(1)
		return snapshot.Result{}
	})
	changes := make(chan struct{})
	done := make(chan struct{})
	startObservation(t, s, func(ctx context.Context) {
		defer close(done)
		s.runNative(ctx, changes, s.take, func(snapshot.Result) bool { return true }, stateOf, nil)
	})
	start, err := s.Observe("", 4, 0)
	if err != nil || start.Outcome != content.SourcePageOutcomePage {
		t.Fatalf("start: %+v %v", start, err)
	}
	close(changes)
	<-done
	refused, err := s.Observe(start.Cursor, 4, MaxWaitMs)
	if err != nil || refused.Outcome != content.SourcePageOutcomeUnavailable || s.observeMechanism() != watch.None || calls.Load() != 1 {
		t.Fatalf("retired watch gave a live answer: %d calls, %+v %v", calls.Load(), refused, err)
	}
}

func TestFixedRootMissingConsumesNoStoreReads(t *testing.T) {
	var calls atomic.Int64
	s := New(func() snapshot.Result {
		calls.Add(1)
		return snapshot.Result{}
	})
	root := filepath.Join(t.TempDir(), "absent")
	stop := s.WatchFixedRoots(t.Context(), []string{root}, func(func(string)) snapshot.Result { return s.take() })
	t.Cleanup(stop)
	refused, err := s.Observe("", 4, 0)
	if err != nil || refused.Outcome != content.SourcePageOutcomeUnavailable || s.observeMechanism() != watch.None || calls.Load() != 0 {
		t.Fatalf("missing root did not fail closed: %d calls, %+v %v", calls.Load(), refused, err)
	}
}

func TestBlockedNativeStartupRetiresWithoutBlockingSnapshot(t *testing.T) {
	entry := func(name string) snapshot.Result {
		return snapshot.Result{Page: content.SourcePage{
			Outcome: content.SourcePageOutcomePage,
			Stores:  []content.Store{{Name: name, Locator: ".", Rule: "fixture", Present: true, Placement: content.PlacementLocal, Errors: []content.StoreError{}}},
		}}
	}
	s := New(func() snapshot.Result { return entry("on-demand") })
	s.TakeWait = time.Second
	entered, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	stop := s.startNative(t.Context(), func(ctx context.Context, started *nativeStartup) {
		s.runNative(ctx, nil, func() snapshot.Result {
			close(entered)
			<-release
			return entry("late-native")
		}, func(snapshot.Result) bool { return true }, stateOf, started)
	})
	t.Cleanup(stop)
	select {
	case <-entered:
	default:
		t.Fatal("startup never entered the blocked native walk")
	}
	s.takeMu.Lock()
	retired := s.inflight
	s.takeMu.Unlock()
	if retired == nil || !retired.retired() || s.observeMechanism() != watch.None {
		t.Fatal("the blocked startup walk kept observation coverage")
	}
	type answer struct {
		page content.SourcePage
		err  error
	}
	fresh := make(chan answer, 1)
	go func() {
		page, err := s.Snapshot("", 8)
		fresh <- answer{page, err}
	}()
	select {
	case got := <-fresh:
		if got.err != nil || len(got.page.Stores) != 1 || got.page.Stores[0].Name != "on-demand" {
			t.Fatalf("snapshot: %+v %v", got.page, got.err)
		}
	case <-time.After(s.TakeWait):
		t.Fatal("fresh Snapshot waited for the retired native read")
	}
	close(release)
	<-retired.done
	s.takeMu.Lock()
	cached := s.last
	s.takeMu.Unlock()
	if s.observeMechanism() != watch.None || cached == nil || cached.Page.Stores[0].Name != "on-demand" {
		t.Fatal("retired native read promoted coverage or replaced the on-demand cache")
	}
}

func TestNativeStartupTimeoutDoesNotWaitForJournalSerialization(t *testing.T) {
	s := New(func() snapshot.Result { return snapshot.Result{} })
	s.TakeWait = time.Second
	preparing, release := make(chan *nativeStartup, 1), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	start := make(chan func(), 1)
	go func() {
		start <- s.startNative(t.Context(), func(ctx context.Context, started *nativeStartup) {
			prepare := func(r snapshot.Result) map[string]entry {
				preparing <- started
				<-release
				return stateOf(r)
			}
			s.runNative(ctx, nil, s.take, func(snapshot.Result) bool { return true }, prepare, started)
		})
	}()
	var decision *nativeStartup
	select {
	case decision = <-preparing:
	case <-time.After(s.TakeWait):
		t.Fatal("startup never entered journal serialization")
	}
	var stop func()
	startupBound := 2 * s.TakeWait
	select {
	case stop = <-start:
	case <-time.After(startupBound):
		t.Fatal("startup timeout waited for journal serialization")
	}
	if decision.decision.Load() != startupExpired {
		t.Fatal("timeout failed to close the startup fence")
	}
	observed := make(chan content.SourcePage, 1)
	go func() {
		page, _ := s.Observe("", 1, 0)
		observed <- page
	}()
	select {
	case page := <-observed:
		if page.Outcome != content.SourcePageOutcomeUnavailable {
			t.Fatalf("timed out startup observed as native: %+v", page)
		}
	case <-time.After(s.TakeWait):
		t.Fatal("Observe waited for journal serialization")
	}
	close(release)
	stop()
	s.mu.Lock()
	native, generation := s.native, s.cursorGeneration
	s.mu.Unlock()
	if native || generation != 0 {
		t.Fatalf("late serialization committed generation %d, native %t", generation, native)
	}
}

func TestFixedRootNativeObservesNewNestedContent(t *testing.T) {
	if watch.DirsPlatformAPI != "ReadDirectoryChangesW" && watch.DirsPlatformAPI != "inotify" {
		t.Skip("fixed-root native tree coverage is unavailable")
	}
	root := t.TempDir()
	s, take := fixedRootFixture(t, root)
	stop := s.WatchFixedRoots(t.Context(), []string{root}, take)
	t.Cleanup(stop)
	start, err := s.Observe("", 8, 0)
	if err != nil || start.Outcome != content.SourcePageOutcomePage {
		t.Fatalf("start: %+v %v", start, err)
	}
	dir := filepath.Join(root, "new")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "pending.gguf.part")
	if err := os.WriteFile(file, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	page, err := s.Observe(start.Cursor, 8, MaxWaitMs)
	if err != nil || len(page.Changes) != 1 || page.Changes[0].Target != "fixed/new/pending.gguf.part" || page.Changes[0].Kind != content.SourceChangeKindAdded {
		t.Fatalf("new nested file: %+v %v", page, err)
	}
	if err := os.WriteFile(file, []byte("changed size"), 0o600); err != nil {
		t.Fatal(err)
	}
	updated, err := s.Observe(page.Cursor, 8, MaxWaitMs)
	if err != nil || len(updated.Changes) != 2 || updated.Changes[0].Kind != content.SourceChangeKindRemoved || updated.Changes[1].Kind != content.SourceChangeKindAdded {
		t.Fatalf("in-place nested change: %+v %v", updated, err)
	}
}

func fixedRootFixture(t *testing.T, root string) (*Source, func(func(string)) snapshot.Result) {
	t.Helper()
	env := fixture.Env(t.TempDir(), nil)
	env.IgnoreEnvironmentRoots = true
	env.Config.ExtraRoots = []source.ExtraRoot{{Store: "fixed", Path: root}}
	take := func(beforeListing func(string)) snapshot.Result {
		selected := env
		selected.BeforeListing = beforeListing
		return snapshot.Take(selected, []source.Adapter{extra.New()})
	}
	return New(func() snapshot.Result { return take(nil) }), take
}

func TestFixedRootStartupFencesPreBaselineCursor(t *testing.T) {
	if watch.DirsPlatformAPI != "ReadDirectoryChangesW" && watch.DirsPlatformAPI != "inotify" {
		t.Skip("fixed-root native tree coverage is unavailable")
	}
	root := t.TempDir()
	s, take := fixedRootFixture(t, root)
	before, err := s.Snapshot("", 8)
	if err != nil || before.Outcome != content.SourcePageOutcomePage || before.Cursor == "" || len(before.Objects) != 0 {
		t.Fatalf("before startup: %+v %v", before, err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	ready := make(chan func(), 1)
	var once sync.Once
	go func() {
		ready <- s.WatchFixedRoots(t.Context(), []string{root}, func(arm func(string)) snapshot.Result {
			once.Do(func() { close(entered); <-release })
			return take(arm)
		})
	}()
	select {
	case <-entered:
	case stop := <-ready:
		stop()
		t.Fatal("startup failed before the held baseline")
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	select {
	case stop := <-ready:
		stop()
		t.Fatal("startup did not wait for the baseline")
	default:
	}
	if err := os.WriteFile(filepath.Join(root, "before-baseline.part"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	close(release)
	stop := <-ready
	t.Cleanup(stop)
	if page, err := s.Observe(before.Cursor, 8, 0); err != nil || page.Outcome != content.SourcePageOutcomeGap {
		t.Fatalf("pre-baseline cursor was accepted: %+v %v", page, err)
	}
	after, err := s.Snapshot("", 8)
	if err != nil || after.Cursor == before.Cursor || len(after.Objects) != 1 || after.Objects[0].Object.Locator != "before-baseline.part" {
		t.Fatalf("baseline requires fresh snapshot: %+v %v", after, err)
	}
}

func parkedObservationRetires(t *testing.T, root string, change func()) *Source {
	t.Helper()
	s, take := fixedRootFixture(t, root)
	stop := s.WatchFixedRoots(t.Context(), []string{root}, take)
	t.Cleanup(stop)
	start, err := s.Observe("", 8, 0)
	if err != nil || start.Outcome != content.SourcePageOutcomePage {
		t.Fatalf("failed to arm source: %+v %v", start, err)
	}
	type outcome struct {
		page content.SourcePage
		err  error
	}
	parked, result := make(chan struct{}), make(chan outcome, 1)
	var once sync.Once
	go func() {
		page, err := s.observeContext(t.Context(), start.Cursor, 8, MaxWaitMs, func() error {
			once.Do(func() { close(parked) })
			return nil
		})
		result <- outcome{page, err}
	}()
	select {
	case <-parked:
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	change()
	got := <-result
	if got.err != nil || got.page.Outcome != content.SourcePageOutcomeUnavailable || s.observeMechanism() != watch.None {
		t.Fatalf("old path watcher stayed native: %+v %v", got.page, got.err)
	}
	return s
}

func assertFreshObject(t *testing.T, s *Source, name string) {
	t.Helper()
	now, err := s.Snapshot("", 8)
	if err != nil || len(now.Objects) != 1 || now.Objects[0].Object.Locator != name {
		t.Fatalf("fresh snapshot missed %q: %+v %v", name, now, err)
	}
}

func makeTopologyFixture(t *testing.T) (parent, ancestor, root string) {
	t.Helper()
	parent = t.TempDir()
	ancestor = filepath.Join(parent, "ancestor")
	root = filepath.Join(ancestor, "middle", "store")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return parent, ancestor, root
}

func replaceFixtureTree(t *testing.T, original, retired, root string) {
	t.Helper()
	if err := os.Rename(original, retired); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "replacement.part"), []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
}
