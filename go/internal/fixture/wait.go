package fixture

import (
	"context"
	"testing"
	"time"

	content "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"
)

// waitMargin is the part of a test's deadline its waits leave unused, so the
// test reports its own failure before go test panics on the deadline.
const waitMargin = 2 * time.Second

// maxObserveWaitMs is the longest wait one Observe call accepts (inventory
// source contract, wait_ms).
const maxObserveWaitMs = 30000

// WaitDeadline is when a test stops waiting for an event it expects: its own
// deadline less waitMargin, or ten minutes from now, go test's default
// timeout, when the run has no deadline.
func WaitDeadline(t testing.TB) time.Time {
	t.Helper()
	if d, ok := t.(interface{ Deadline() (time.Time, bool) }); ok {
		if deadline, set := d.Deadline(); set {
			return deadline.Add(-waitMargin)
		}
	}
	return time.Now().Add(10 * time.Minute)
}

// WaitContext derives from parent and ends at WaitDeadline. A call made with
// it, such as a FrameClient call through WithContext, fails at that bound.
func WaitContext(t testing.TB, parent context.Context) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithDeadline(parent, WaitDeadline(t))
}

// AwaitChanges observes from cursor until a page reports changes, and
// returns that page. A page with another outcome, or an error, returns at
// once. Each call waits at most the contract's longest wait; the last one
// ends at WaitDeadline and returns its quiet page.
func AwaitChanges(t testing.TB, observe func(cursor string, limit, waitMs int64) (content.SourcePage, error), cursor string, limit int64) (content.SourcePage, error) {
	t.Helper()
	deadline := WaitDeadline(t)
	for {
		wait := min(time.Until(deadline).Milliseconds(), maxObserveWaitMs)
		page, err := observe(cursor, limit, max(wait, 0))
		if err != nil || page.Outcome != content.SourcePageOutcomePage || len(page.Changes) != 0 || !time.Now().Before(deadline) {
			return page, err
		}
	}
}
