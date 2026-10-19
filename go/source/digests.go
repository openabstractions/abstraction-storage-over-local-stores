package source

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/openabstractions/abstraction-storage/go/storeconfig"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	cas "github.com/openabstractions/abstraction-cas/go"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/go/privatedir"
	content "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"
)

// Digests is the record of whole-file SHA-256 digests this reader takes for
// LS-12, keyed by path and the opaque held-file stamp it had when hashed.
// The stamp includes identity, size and available change/modified/birth times.
// A file is hashed once, in the background; a changed stamp hashes
// it again, so a same-size replacement renamed in with the old time is
// hashed again too. The record lives in a folder private to this account
// in OA's own cache, never inside a store (LS-7), and survives a restart of
// the provider when it names a file. inventoryd's sources and residencyd
// share the record: each reads it again when another process wrote it. A nil
// *Digests hashes nothing.
type Digests struct {
	mu   sync.Mutex
	file string
	at   map[string]digestEntry
	// seen is the record file's size and time when this process last read
	// or wrote it.
	seen recordState
	// reader hashes nothing; its one write is Forget.
	reader bool
	// failed holds the last hashing failure per path, for the stamp it was
	// taken at; a new stamp queues the file again.
	failed map[string]digestFailure
	// waiting holds the files a caller waits for: an on-demand request or
	// a recheck. Its own worker reads them beside the worker of queue,
	// which holds the hashes a listing asks for in the background, so a
	// load's hash never waits behind a listing's large file.
	waiting []digestEntry
	queue   []digestEntry
	queued  map[string]bool
	// rechecks holds the callers waiting for a recheck of each path.
	rechecks map[string][]func(before, after string)
	// working is whether the worker of queue, then of waiting, runs.
	working [2]bool
	ran     bool
	idle    *sync.Cond
}

type recordState struct{ size, modified int64 }

type digestEntry struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
	Stamp    string `json:"stamp"`
	SHA256   string `json:"sha256"`
	// Rechecked marks a digest a recheck took after a reader reported
	// other bytes; that file is not rechecked again at this stamp.
	Rechecked bool `json:"rechecked,omitempty"`
}

type digestFailure struct {
	key digestEntry
	err error
}

type digestDocument struct {
	Version int           `json:"version"`
	Files   []digestEntry `json:"files"`
}

// digestRecordVersion is the record file's format version; a file of
// another version is ignored and every pinned file is hashed again.
// Version 3 replaces identity-only metadata with the held-file change stamp.
// Older records are ignored and rehashed; their missing change time is unknown.
const digestRecordVersion = 3

// ErrPending reports a file queued for hashing: its digest is not known
// yet, and a later lookup answers it.
var ErrPending = errors.New("digest pending: the file is being hashed")

// NewDigests is a record kept in the JSON file at file, read now if it
// exists in a folder private to this account. An empty file keeps the
// record in memory for this process only. A record that cannot be read or
// parsed, or whose folder is not private, is ignored: the files it named
// are hashed again, which costs time and loses nothing. The record's
// private folder is made now, so a reader can follow the record's writes
// from the first one.
func NewDigests(file string) *Digests {
	d := &Digests{file: file, at: map[string]digestEntry{}, failed: map[string]digestFailure{}, queued: map[string]bool{}}
	d.idle = sync.NewCond(&d.mu)
	if file != "" {
		//unchecked: a folder that cannot be made now is made, or refused, at the record's first write
		_ = privatedir.Ensure(filepath.Dir(file))
	}
	d.reloadLocked()
	return d
}

// NewDigestReader is the record another process keeps at file, read again
// whenever that process writes it. It hashes nothing: SHA256 answers only
// what the record holds, and ErrPending for any other file. Its one write
// is Forget. residencyd reads inventoryd's record through it.
func NewDigestReader(file string) *Digests {
	d := NewDigests(file)
	d.reader = true
	return d
}

// reloadLocked reads the record file again when it changed since this
// process last read or wrote it. A record that cannot be read or parsed, or
// whose folder is not private, leaves what this process holds.
func (d *Digests) reloadLocked() {
	if d.file == "" {
		return
	}
	info, err := os.Stat(d.file)
	if err != nil {
		return
	}
	state := recordState{size: info.Size(), modified: info.ModTime().UnixNano()}
	if state == d.seen {
		return
	}
	d.seen = state
	if privatedir.CheckDir(filepath.Dir(d.file)) != nil {
		return
	}
	b, err := os.ReadFile(d.file)
	if err != nil {
		return
	}
	if at, ok := parseRecord(b); ok {
		d.at = at
	}
}

// parseRecord reads a record file's entries. A record of another version or
// one that does not parse answers false.
func parseRecord(b []byte) (map[string]digestEntry, bool) {
	var doc digestDocument
	if json.Unmarshal(b, &doc) != nil || doc.Version != digestRecordVersion {
		return nil, false
	}
	at := make(map[string]digestEntry, len(doc.Files))
	for _, e := range doc.Files {
		if e.Path != "" && e.Stamp != "" && len(e.SHA256) == sha256.Size*2 {
			at[e.Path] = e
		}
	}
	return at, true
}

// Forget drops path's recorded digest, in this process and in the record
// file, and reports whether the record held one. A lender whose proof found
// other bytes than the recorded digest calls it, and the next listing hashes
// the file again.
func (d *Digests) Forget(path string) bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reloadLocked()
	if _, ok := d.at[path]; !ok {
		return false
	}
	//unchecked: as in work, a failed write loses only the record's survival across a restart
	d.change(func(at map[string]digestEntry) { delete(at, path) })
	return true
}

// SHA256 is the lowercase hex SHA-256 of the regular file at path, which a
// caller's walk saw with the given size and modification time. It never
// reads the file's content itself: a record for the same path, size, time
// and held-file stamp answers at once, and any other file is queued for one
// background hash and answers ErrPending until that hash ends. A file that
// changed while it was hashed, or is no regular file of the stated size,
// answers the error that hash met until its stamp changes. Stamps are cache
// invalidators with identity.FileStamp's limitations, not content proofs.
func (d *Digests) SHA256(path string, size int64, modified time.Time) (string, error) {
	return d.sha256(path, size, modified, false)
}

// sha256 is SHA256; waited queues the file ahead of every background hash.
func (d *Digests) sha256(path string, size int64, modified time.Time, waited bool) (string, error) {
	if d == nil {
		return "", errors.New("no digest record: pinned files are not hashed")
	}
	f, err := openShared(path)
	if err != nil {
		return "", err
	}
	stamp, _, err := identity.FileStamp(f)
	f.Close()
	if err != nil {
		return "", err
	}
	key := digestEntry{Path: path, Size: size, Modified: modified.UTC().Format(time.RFC3339Nano), Stamp: stamp}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reloadLocked()
	if e, ok := d.at[path]; ok && sameFile(e, key) {
		return e.SHA256, nil
	}
	if f, ok := d.failed[path]; ok && sameFile(f.key, key) {
		return "", f.err
	}
	if d.reader {
		return "", ErrPending
	}
	d.enqueueLocked(key, waited)
	return "", ErrPending
}

// enqueueLocked queues key for the worker and starts it. A waited file goes
// ahead of every background hash; one the background queue already holds
// moves ahead.
func (d *Digests) enqueueLocked(key digestEntry, waited bool) {
	if d.queued[key.Path] {
		if !waited {
			return
		}
		at := slices.IndexFunc(d.queue, func(e digestEntry) bool { return e.Path == key.Path })
		if at < 0 {
			return
		}
		d.queue = slices.Delete(d.queue, at, at+1)
	}
	d.queued[key.Path] = true
	if waited {
		d.waiting = append(d.waiting, key)
	} else {
		d.queue = append(d.queue, key)
	}
	if lane := laneOf(waited); !d.working[lane] {
		d.working[lane] = true
		go d.work(waited)
	}
}

// laneOf is the index in working of the worker for waited files or not.
func laneOf(waited bool) int {
	if waited {
		return 1
	}
	return 0
}

// nextLocked takes the next file the worker of waited files, or of
// background files, reads.
func (d *Digests) nextLocked(waited bool) (digestEntry, bool) {
	if waited {
		if len(d.waiting) == 0 {
			return digestEntry{}, false
		}
		key := d.waiting[0]
		d.waiting = d.waiting[1:]
		return key, true
	}
	if len(d.queue) > 0 {
		key := d.queue[0]
		d.queue = d.queue[1:]
		return key, true
	}
	return digestEntry{}, false
}

func sameFile(a, b digestEntry) bool {
	return a.Size == b.Size && a.Modified == b.Modified && a.Stamp == b.Stamp
}

// work hashes queued files one at a time, so a listing never waits on a
// read of many gigabytes and two listings never hash one file twice.
func (d *Digests) work(waited bool) {
	restore := backgroundIO()
	defer restore()
	d.mu.Lock()
	for {
		key, ok := d.nextLocked(waited)
		if !ok {
			break
		}
		d.mu.Unlock()
		sum, err := hashOne(key)
		d.mu.Lock()
		delete(d.queued, key.Path)
		d.ran = true
		waiting := d.rechecks[key.Path]
		delete(d.rechecks, key.Path)
		before := ""
		if e, ok := d.at[key.Path]; ok {
			before = e.SHA256
		}
		if err != nil {
			d.failed[key.Path] = digestFailure{key: key, err: err}
			d.answerRechecks(waiting, before, "")
			continue
		}
		delete(d.failed, key.Path)
		key.SHA256 = sum
		key.Rechecked = len(waiting) > 0
		d.answerRechecks(waiting, before, sum)
		//unchecked: the digest is right whether or not the record file is written; a failed write loses only the record's survival across a restart of the provider
		d.change(func(at map[string]digestEntry) { at[key.Path] = key })
	}
	d.working[laneOf(waited)] = false
	d.idle.Broadcast()
	d.mu.Unlock()
}

// answerRechecks tells each waiting caller the digest the record held
// before the hash and the one the bytes have; after is empty when the hash
// failed. Each answer runs on its own goroutine, outside d.mu.
func (d *Digests) answerRechecks(waiting []func(before, after string), before, after string) {
	for _, done := range waiting {
		go done(before, after)
	}
}

// Recheck queues one background hash of the regular file at path, read
// from a handle opened for that hash, because a reader found bytes other
// than its recorded digest. A record a recheck made at the file's current
// stamp answers at once and nothing is hashed. done, when set, hears the
// digest recorded before and the digest the bytes have; after is empty
// when the hash failed. The record then holds the bytes' digest with the
// rechecked mark. The file is never changed or removed. A file whose hash
// failed at its current stamp answers at once with an empty after and is
// not read again; a path already waiting for a recheck keeps that one
// waiter, and a later report adds none.
func (d *Digests) Recheck(path string, done func(before, after string)) error {
	if d == nil || d.reader {
		return errors.New("no digest record: nothing is hashed")
	}
	if err := identity.LocalPath(path); err != nil {
		return fmt.Errorf("not hashed: %w", err)
	}
	f, err := openShared(path)
	if err != nil {
		return err
	}
	stamp, info, err := identity.FileStamp(f)
	f.Close()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not hashed: %s is no regular file", path)
	}
	key := digestEntry{Path: path, Size: info.Size(), Modified: info.ModTime().UTC().Format(time.RFC3339Nano), Stamp: stamp}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reloadLocked()
	if e, ok := d.at[path]; ok && sameFile(e, key) && e.Rechecked {
		if done != nil {
			go done(e.SHA256, e.SHA256)
		}
		return nil
	}
	if f, ok := d.failed[path]; ok && sameFile(f.key, key) {
		if done != nil {
			before := ""
			if e, ok := d.at[path]; ok {
				before = e.SHA256
			}
			go done(before, "")
		}
		return nil
	}
	if _, waiting := d.rechecks[path]; waiting {
		return nil
	}
	if d.rechecks == nil {
		d.rechecks = map[string][]func(before, after string){}
	}
	if done == nil {
		done = func(before, after string) {}
	}
	d.rechecks[path] = []func(before, after string){done}
	d.enqueueLocked(key, true)
	return nil
}

// Recorded answers path's SHA-256 from the record alone: a record for the
// same path, size and time whose held stamp still matches. It queues
// nothing and opens the file only when a record names it, so a listing
// that asks it of every file hashes nothing (LS-6).
func (d *Digests) Recorded(path string, size int64, modified time.Time) (string, bool) {
	if d == nil {
		return "", false
	}
	at := modified.UTC().Format(time.RFC3339Nano)
	d.mu.Lock()
	d.reloadLocked()
	e, ok := d.at[path]
	d.mu.Unlock()
	if !ok || e.Size != size || e.Modified != at {
		return "", false
	}
	f, err := openShared(path)
	if err != nil {
		return "", false
	}
	stamp, _, err := identity.FileStamp(f)
	f.Close()
	if err != nil || stamp != e.Stamp {
		return "", false
	}
	return e.SHA256, true
}

// RecordedHeld is Recorded for the file the caller holds open as f at
// path: the stamp, size and time are read from f's handle, never from a
// new open of the path. It hashes nothing.
func (d *Digests) RecordedHeld(f *os.File, path string) (string, bool) {
	if d == nil || f == nil {
		return "", false
	}
	stamp, info, err := identity.FileStamp(f)
	if err != nil {
		return "", false
	}
	d.mu.Lock()
	d.reloadLocked()
	e, ok := d.at[path]
	d.mu.Unlock()
	if !ok || e.Size != info.Size() || e.Modified != info.ModTime().UTC().Format(time.RFC3339Nano) || stamp != e.Stamp {
		return "", false
	}
	return e.SHA256, true
}

// Request queues one on-demand hash of the weights file at path (LS-13): a
// file on a local volume, of the given size and time, that the record does
// not answer yet. It returns at once; the hash runs in the background, at
// background IO priority on Windows, and Recorded answers it afterwards. A
// file on a remote or device volume is refused, and never read.
func (d *Digests) Request(path string, size int64, modified time.Time) error {
	if d == nil || d.reader {
		return errors.New("no digest record: nothing is hashed")
	}
	if err := identity.LocalPath(path); err != nil {
		return fmt.Errorf("not hashed: %w", err)
	}
	if _, ok := d.Recorded(path, size, modified); ok {
		return nil
	}
	if _, err := d.sha256(path, size, modified, true); err != nil && !errors.Is(err, ErrPending) {
		return err
	}
	return nil
}

// ContentDigest is the digest a listing shows for a weights file its store
// names by no SHA-256: the one an earlier on-demand hash recorded (LS-13),
// while the file's size, time and held stamp are unchanged; otherwise "" and
// evidence none. It hashes nothing. A partial download, a pickle and a file
// that is not weights have none.
func ContentDigest(env Env, full, rel string, size int64, modified time.Time, extraWeights ...string) (string, content.Evidence) {
	if env.Digests == nil || IsPartial(rel) || !IsWeights(rel, extraWeights...) || IsPickle(full, rel) {
		return "", content.EvidenceNone
	}
	sum, ok := env.Digests.Recorded(full, size, modified)
	if !ok {
		return "", content.EvidenceNone
	}
	return "sha256:" + sum, content.EvidenceHashed
}

// Wait blocks until no file is queued or being hashed, and reports whether
// any hash ended since the previous Wait. `inventoryd snapshot` waits once
// so its one listing names what it hashed; serve never waits.
func (d *Digests) Wait() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for d.working[0] || d.working[1] {
		d.idle.Wait()
	}
	ran := d.ran
	d.ran = false
	return ran
}

// Keep drops every record under root whose path is not in seen: a file a
// listing of root no longer found leaves the record.
func (d *Digests) Keep(root string, seen map[string]bool) {
	if d == nil || d.reader {
		return
	}
	prefix := filepath.Clean(root) + string(filepath.Separator)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reloadLocked()
	dropped := false
	for p := range d.at {
		if strings.HasPrefix(p, prefix) && !seen[p] {
			delete(d.at, p)
			dropped = true
		}
	}
	for p := range d.failed {
		if strings.HasPrefix(p, prefix) && !seen[p] {
			delete(d.failed, p)
		}
	}
	if dropped {
		//unchecked: as in work, a failed write loses only the record's survival across a restart
		d.change(func(at map[string]digestEntry) {
			for p := range at {
				if strings.HasPrefix(p, prefix) && !seen[p] {
					delete(at, p)
				}
			}
		})
	}
}

// hashFile reads the whole file once, through a handle that lets another
// program delete or rename it meanwhile. The handle must be a regular file
// of the key's size, time and stamp before and after the read. A detected
// replacement or write is not recorded; FileStamp's metadata limits remain.
// hashOne hashes one queued file; a test holds it at a point it controls.
var hashOne = hashFile

func hashFile(key digestEntry) (string, error) {
	f, err := openShared(key.Path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	same := func() error {
		stamp, st, err := identity.FileStamp(f)
		if err != nil {
			return err
		}
		switch {
		case !st.Mode().IsRegular():
			return fmt.Errorf("%s is not a regular file", key.Path)
		case st.Size() != key.Size || st.ModTime().UTC().Format(time.RFC3339Nano) != key.Modified || stamp != key.Stamp:
			return fmt.Errorf("%s changed since it was listed", key.Path)
		}
		return nil
	}
	if err := same(); err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", err
	}
	if n != key.Size {
		return "", fmt.Errorf("%s: read %d bytes, listed %d", key.Path, n, key.Size)
	}
	if err := same(); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// change applies edit to the record under the record's cas lock, to the
// entries the file holds at that moment, so another process's write between
// this process's reads stays. The file is replaced whole, so a reader never
// sees half a record. A record that cannot be written keeps the edit in this
// process and logs why.
func (d *Digests) change(edit func(map[string]digestEntry)) error {
	if d.file == "" {
		edit(d.at)
		return nil
	}
	recordWriting(d)
	if err := privatedir.Ensure(filepath.Dir(d.file)); err != nil {
		log.Printf("source: digest record %s kept in this process only: %v", d.file, err)
		edit(d.at)
		return err
	}
	var next map[string]digestEntry
	err := cas.Change(d.file, func(cur []byte) ([]byte, error) {
		at, ok := parseRecord(cur)
		if !ok {
			// A record that does not parse is rewritten from the entries
			// this process holds.
			if len(cur) > 0 {
				log.Printf("source: digest record %s does not parse; rewriting it from %d held entries", d.file, len(d.at))
			}
			at = maps.Clone(d.at)
		}
		edit(at)
		doc := digestDocument{Version: digestRecordVersion, Files: make([]digestEntry, 0, len(at))}
		for _, e := range at {
			doc.Files = append(doc.Files, e)
		}
		sort.Slice(doc.Files, func(i, j int) bool { return doc.Files[i].Path < doc.Files[j].Path })
		b, err := json.MarshalIndent(doc, "", " ")
		if err != nil {
			return nil, err
		}
		next = at
		return append(b, '\n'), nil
	})
	if err != nil {
		log.Printf("source: digest record %s kept in this process only: %v", d.file, err)
		edit(d.at)
		return err
	}
	d.at = next
	if info, err := os.Stat(d.file); err == nil {
		d.seen = recordState{size: info.Size(), modified: info.ModTime().UnixNano()}
	}
	return nil
}

// recordWriting runs before a record write; tests replace it to place another
// writer's write there.
var recordWriting = func(*Digests) {}

// DigestRecordPath is where inventoryd keeps its digest record: a folder
// private to this account in the per-user cache class under LocalData,
// never inside a store.
func (e Env) DigestRecordPath() string {
	return storeconfig.DigestRecordPath(e.GOOS, e.Home, e.Getenv)
}
