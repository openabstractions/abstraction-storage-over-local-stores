package source

import (
	"path/filepath"
	"strings"
	"time"

	identity "github.com/openabstractions/abstraction-identity"
	content "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"
)

// RecheckedDigest answers the SHA-256 a recheck recorded for the file at
// path while the file still has the stamp that recheck hashed. Only paths
// whose record carries the rechecked mark are opened.
func (d *Digests) RecheckedDigest(path string) (string, bool) {
	if d == nil {
		return "", false
	}
	d.mu.Lock()
	d.reloadLocked()
	e, ok := d.at[path]
	d.mu.Unlock()
	if !ok || !e.Rechecked {
		return "", false
	}
	f, err := openShared(path)
	if err != nil {
		return "", false
	}
	stamp, info, err := identity.FileStamp(f)
	f.Close()
	if err != nil || stamp != e.Stamp || info.Size() != e.Size || info.ModTime().UTC().Format(time.RFC3339Nano) != e.Modified {
		return "", false
	}
	return e.SHA256, true
}

// PreferRechecked replaces the digest a store names a file by with the one
// a recheck recorded for it, while the file keeps the stamp that recheck
// hashed. A file whose name says one digest and whose bytes hash to another
// is then listed under the digest its bytes have. A file changed after the
// recheck is listed by its name again.
func PreferRechecked(env Env, o *StoreObservation) {
	if env.Digests == nil || o.Locator == "" || o.Placement != content.PlacementLocal {
		return
	}
	rechecked := func(locator, digest string) (string, bool) {
		if digest == "" || locator == "" || strings.Contains(locator, "!/") {
			return "", false
		}
		sum, ok := env.Digests.RecheckedDigest(filepath.Join(o.Locator, filepath.FromSlash(locator)))
		if !ok || "sha256:"+sum == digest {
			return "", false
		}
		return "sha256:" + sum, true
	}
	for i := range o.Objects {
		if d, ok := rechecked(o.Objects[i].Locator, o.Objects[i].Digest); ok {
			o.Objects[i].Digest, o.Objects[i].Evidence = d, content.EvidenceHashed
		}
	}
	for i := range o.Manifests {
		for j := range o.Manifests[i].Manifest.Entries {
			e := &o.Manifests[i].Manifest.Entries[j]
			if d, ok := rechecked(e.Locator, e.Digest); ok {
				e.Digest, e.Evidence = d, content.EvidenceHashed
			}
		}
	}
}
