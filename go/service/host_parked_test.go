package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
	content "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"
	watch "github.com/openabstractions/abstraction-watch/go"
)

type fixedRootTestTransport struct {
	ctx context.Context
	*listen.FrameSession
}

func (t fixedRootTestTransport) ExchangeFrame(frame []byte) ([]byte, error) {
	return t.ExchangeFrameContext(t.ctx, frame)
}

func (t fixedRootTestTransport) ExchangeFrameParked(frame []byte, timed func(int64) ([]byte, error), parked func(*int64) ([]byte, error)) ([]byte, bool, error) {
	return t.ExchangeFrameParkedContext(t.ctx, frame, timed, parked)
}

func TestFixedRootHostParksOneVerifiedObserveUntilNativeChange(t *testing.T) {
	if watch.DirsPlatformAPI != "ReadDirectoryChangesW" && watch.DirsPlatformAPI != "inotify" {
		t.Skip("fixed-root native tree coverage is unavailable")
	}
	root := t.TempDir()
	src, take := fixedRootFixture(t, root)
	t.Cleanup(src.WatchFixedRoots(t.Context(), []string{root}, take))
	const legacyWindow = time.Duration(MaxWaitMs) * time.Millisecond
	// Observe must outlast the legacy wait by one second. A second full
	// observation window leaves room for scheduling and the native wake.
	const quietWindow = legacyWindow + time.Second
	ctx, stop := context.WithTimeout(t.Context(), quietWindow+legacyWindow)
	t.Cleanup(stop)
	endpoint := listen.Endpoint(fmt.Sprintf("inventoryd-park-%d-%d", os.Getpid(), serial.Add(1)))
	host, err := Listen(endpoint, src)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- host.Serve(ctx) }()
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), legacyWindow)
		defer cancel()
		if err := host.Close(); err != nil {
			t.Error(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-cleanup.Done():
			t.Error("inventoryd did not release its call")
		}
	})
	self, err := identity.Self()
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	frames := listen.FrameClient{Endpoint: endpoint, MaxFrame: MaxFrameBytes, Server: &listen.ServerExpectation{
		Principal: self, Program: identity.CanonicalProgramPath(executable),
	}}
	session, err := frames.OpenSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	})
	client := content.NewInventorySourceClient(fixedRootTestTransport{ctx, session})
	start, err := client.Observe("", 8, 0)
	if err != nil || start.Outcome != content.SourcePageOutcomePage || start.Cursor == "" {
		t.Fatalf("initial observation: %+v, %v", start, err)
	}
	type answer struct {
		page content.SourcePage
		err  error
	}
	reply := make(chan answer, 1)
	go func() {
		page, err := client.Observe(start.Cursor, 8, MaxWaitMs)
		reply <- answer{page, err}
	}()
	for src.observe.Waiting() == 0 {
		select {
		case response := <-reply:
			t.Fatalf("Observe returned without parking: %+v", response)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		default:
			runtime.Gosched()
		}
	}
	quiet := time.NewTimer(quietWindow)
	defer quiet.Stop()
	select {
	case response := <-reply:
		t.Fatalf("Observe returned during the old wait window: %+v", response)
	case <-quiet.C:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := os.WriteFile(filepath.Join(root, "parked.gguf.part"), []byte("native event"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case response := <-reply:
		if response.err != nil || len(response.page.Changes) != 1 || response.page.Changes[0].Target != "fixed/parked.gguf.part" {
			t.Fatalf("native wake: %+v", response)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
