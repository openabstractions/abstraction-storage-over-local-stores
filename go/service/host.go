package service

import (
	"context"
	"errors"
	"os/user"
	"sync"
	"time"

	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/listen"
	content "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"
	watch "github.com/openabstractions/abstraction-watch/go"
)

// MaxFrameBytes bounds one request or reply frame. A Snapshot page of 256
// manifests with their entries and holds fits well inside it.
const MaxFrameBytes = 8 << 20

// callBudget bounds one call, including Observe's longest wait.
const callBudget = time.Duration(MaxWaitMs)*time.Millisecond + 10*time.Second

// Host serves one Source on the shared identity-bound native transport: a
// named pipe restricted to this account on Windows, a socket in a
// per-account directory elsewhere. Every call rechecks the bound peer: an
// identity the transport could not obtain is the error code
// caller_unavailable, one below the Program proof is identity_required, and
// a bound peer of another account reads forbidden. Nothing here registers the
// endpoint with the platform or the runtime.
type Host struct {
	source   *Source
	listener listen.Listener
	owner    string
	ctx      context.Context
	cancel   context.CancelFunc
	once     sync.Once
	workers  sync.WaitGroup
	slots    listen.CallAdmission
	parked   bool

	lifecycle sync.Mutex
	serving   bool
	// OnError, assigned before Serve, hears failed calls.
	OnError func(error)
}

// Listen binds endpoint for source. The endpoint is explicit; Listen performs
// no discovery and refuses an endpoint another listener holds.
func Listen(endpoint string, source *Source) (*Host, error) {
	if source == nil {
		return nil, errors.New("inventoryd: source required")
	}
	owner, err := user.Current()
	if err != nil {
		return nil, err
	}
	if owner.Uid == "" {
		return nil, errors.New("inventoryd: service principal unavailable")
	}
	l, err := listen.ListenFramed(endpoint, listen.Program)
	if err != nil {
		return nil, err
	}
	options := listen.SessionOptions{MaxSessions: 16}
	parked := source.observeMechanism() == watch.Native
	if parked {
		options.Capabilities = listen.CapabilityTimeout
		l = listen.SessionsWithParkedWait(l, options)
	} else {
		l = listen.Sessions(l, options)
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Host{source: source, listener: l, owner: owner.Uid, ctx: ctx, cancel: cancel, slots: listen.NewCallAdmission(16), parked: parked}, nil
}

// Close stops accepting and ends waits in progress.
func (h *Host) Close() error {
	var err error
	h.once.Do(func() { h.cancel(); err = h.listener.Close() })
	return err
}

// Serve answers calls until ctx ends or Close.
func (h *Host) Serve(ctx context.Context) error {
	h.lifecycle.Lock()
	if h.serving {
		h.lifecycle.Unlock()
		return errors.New("inventoryd: host already served")
	}
	h.serving = true
	h.lifecycle.Unlock()
	//unchecked: Close is idempotent (sync.Once); this async cancellation callback has no caller to report the error to, and Serve's own deferred Close below is the same no-op afterward
	stop := context.AfterFunc(ctx, func() { h.Close() })
	defer stop()
	defer h.workers.Wait()
	defer h.Close()
	for {
		conn, err := h.listener.Accept()
		if err != nil {
			if ctx.Err() != nil || h.ctx.Err() != nil {
				return nil
			}
			return err
		}
		release, admitted := h.slots.Take(conn)
		if !admitted {
			continue
		}
		h.workers.Add(1)
		go func() {
			defer h.workers.Done()
			defer release()
			defer conn.Close()
			callCtx, cancel := context.WithCancel(h.ctx)
			defer cancel()
			call, err := listen.ReceiveFramed(callCtx, conn, listen.Program, MaxFrameBytes)
			if call != nil {
				defer call.Close()
			}
			if err == nil {
				// The call runs until the caller's timeout_ms or hang-up.
				timed, timedDone := content.CallContext(callCtx, call.Frame)
				err = h.dispatch(timed, call)
				timedDone()
			}
			if err != nil && h.OnError != nil && h.ctx.Err() == nil {
				h.OnError(err)
			}
		}()
	}
}

func (h *Host) dispatch(ctx context.Context, call *listen.FramedCall) error {
	dispatcher := content.InventorySourceDispatcher{Handler: &receiver{host: h, call: call, ctx: ctx}}
	var ordinaryEnd time.Time
	if h.parked {
		dispatcher.HandlerFor = func(ctx context.Context) content.InventorySource {
			ordinaryEnd, _ = ctx.Deadline()
			return &receiver{host: h, call: call, ctx: ctx}
		}
		dispatcher.ParkedObserve = func(_ context.Context, timeoutMs *int64) (content.InventorySource, error) {
			if _, err := call.AdmitParkedWait(h.ctx, timeoutMs, callBudget); err != nil {
				return nil, err
			}
			return &receiver{host: h, call: call, ctx: h.ctx, parked: true}, nil
		}
	}
	reply, err := dispatcher.ExchangeFrameContext(listen.DispatchContext(ctx, call), call.Frame)
	if err != nil {
		return err
	}
	if !ordinaryEnd.IsZero() && !time.Now().Before(ordinaryEnd) {
		return context.DeadlineExceeded
	}
	return call.Reply(reply)
}

type receiver struct {
	host   *Host
	call   *listen.FramedCall
	ctx    context.Context
	parked bool
}

// DescribeMetadata is the generated endpoint dispatcher's optional service
// capability hook. Only an admitted peer learns the live observation mode.
func (r *receiver) DescribeMetadata() ([]string, map[string]string) {
	if forbidden, err := r.admit(); forbidden || err != nil {
		return nil, nil
	}
	return nil, map[string]string{"observe": string(r.host.source.observeMechanism())}
}

// admit returns nil for the service's own account, forbidden for another
// bound account, and a ServiceError when no identity is established.
func (r *receiver) admit() (forbidden bool, err error) {
	peer, err := r.call.Peer()
	if err != nil {
		return false, &content.ServiceError{Code: content.ServiceErrorCodeCallerUnavailable}
	}
	return r.host.admits(peer)
}

func (h *Host) admits(peer *identity.Peer) (forbidden bool, err error) {
	_, verdict := identity.AdmitOwner(peer, identity.Need{User: listen.Program.User}, h.owner)
	if verdict == identity.OwnerIdentityRequired || verdict == identity.OwnerUnavailable {
		return false, &content.ServiceError{Code: content.ServiceErrorCodeIdentityRequired}
	}
	if verdict == identity.OwnerOtherAccount {
		return true, nil
	}
	if verdict != identity.OwnerAdmitted {
		return false, &content.ServiceError{Code: content.ServiceErrorCodeCallerUnavailable}
	}
	return false, nil
}

func (r *receiver) Describe() (content.SourceDescription, error) {
	if forbidden, err := r.admit(); err != nil || forbidden {
		return content.SourceDescription{Outcome: content.SourceDescriptionOutcomeForbidden, Stores: []content.Store{}, Schemes: []string{}, Capabilities: []string{}}, err
	}
	return r.host.source.Describe()
}

func (r *receiver) Snapshot(continuation string, limit int64) (content.SourcePage, error) {
	if forbidden, err := r.admit(); err != nil || forbidden {
		return refusal(content.SourcePageOutcomeForbidden), err
	}
	return r.host.source.Snapshot(continuation, limit)
}

func (r *receiver) Observe(cursor string, maxChanges, waitMs int64) (content.SourcePage, error) {
	if forbidden, err := r.admit(); err != nil || forbidden {
		return refusal(content.SourcePageOutcomeForbidden), err
	}
	forbidden := false
	var admissionErr error
	waiting := r.call.WaitContext()
	if r.parked {
		// The retained call owns the physical deadline and cancels this
		// context at the cutoff without writing a late reply.
		waiting = watch.WithParkedWait(waiting, time.Time{})
	} else if end, ok := r.ctx.Deadline(); r.host.parked && ok {
		var cancel context.CancelFunc
		waiting, cancel = context.WithDeadline(waiting, end)
		defer cancel()
	}
	page, err := r.host.source.observeContext(waiting, cursor, maxChanges, waitMs, func() error {
		forbidden, admissionErr = r.admit()
		if forbidden && admissionErr == nil {
			return errors.New("inventory observation forbidden")
		}
		return admissionErr
	})
	if forbidden {
		return refusal(content.SourcePageOutcomeForbidden), admissionErr
	}
	return page, err
}

func (r *receiver) Verify(target string) (content.SourcePage, error) {
	if forbidden, err := r.admit(); err != nil || forbidden {
		return refusal(content.SourcePageOutcomeForbidden), err
	}
	return r.host.source.Verify(target)
}

func (r *receiver) Recheck(digest, target string) (content.SourcePage, error) {
	if forbidden, err := r.admit(); err != nil || forbidden {
		return refusal(content.SourcePageOutcomeForbidden), err
	}
	return r.host.source.Recheck(digest, target)
}

func (r *receiver) Remove(target string) (content.RemoveResult, error) {
	if forbidden, err := r.admit(); err != nil || forbidden {
		return content.RemoveResult{Outcome: content.RemoveOutcomeForbidden, Holders: []content.Holder{}}, err
	}
	return r.host.source.Remove(target)
}
