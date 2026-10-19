package source

import (
	"context"
	"github.com/openabstractions/abstraction-storage/go/storeconfig"
	"os"
	"path/filepath"
	"sort"

	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/fileid"
)

// StoreRootRefusal names why a configured store root is not read.
type StoreRootRefusal string

const (
	RootNotLocal    StoreRootRefusal = "not_local"
	RootNotFolder   StoreRootRefusal = "not_folder"
	RootLink        StoreRootRefusal = "link"
	RootInsideState StoreRootRefusal = "inside_state"
	// RootVolatile is a folder on a file system whose file keys do not
	// survive a reboot, so its identity cannot be kept.
	RootVolatile StoreRootRefusal = "volatile"
	// RootReplaced is a folder whose file key differs from the one first
	// recorded for its store.
	RootReplaced StoreRootRefusal = "replaced"
)

// StoreRoot is one store's folder from the storage.local_store_roots
// setting, with the file key inventoryd recorded for it, or the refusal that
// keeps it unread.
type StoreRoot struct {
	Store   string
	Folder  string
	FileKey string
	Refusal StoreRootRefusal
}

// CheckStoreRoots checks each configured store folder: absolute and local,
// an existing folder with no junction or symbolic link on its path, on a
// file system with persistent file keys, neither inside nor containing any
// folder in state, except a folder inside stages, Setup's model stages
// folder, which may sit inside a state folder. The first accepted check of a store's folder records its
// file key in recorded under RecordedRootKey; a later check of that folder
// with another key is refused as replaced. recorded is updated in place and
// the roots return in store order.
func CheckStoreRoots(ctx context.Context, roots map[string]string, state []string, stages string, recorded map[string]string) []StoreRoot {
	out := make([]StoreRoot, 0, len(roots))
	for store, folder := range roots {
		root := StoreRoot{Store: store, Folder: folder}
		root.FileKey, root.Refusal = checkStoreRoot(ctx, folder, state, stages)
		if root.Refusal == "" {
			record := RecordedRootKey(store, folder)
			if want, ok := recorded[record]; ok && want != root.FileKey {
				root.Refusal = RootReplaced
			} else {
				recorded[record] = root.FileKey
			}
		}
		out = append(out, root)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Store < out[j].Store })
	return out
}

// sameFolder reports whether a and b name one folder, by cleaned path name
// or by file identity.
func sameFolder(a, b string) bool {
	if identity.SamePathName(a, b) {
		return true
	}
	same, err := identity.SameFile(a, b)
	return err == nil && same
}

func checkStoreRoot(ctx context.Context, folder string, state []string, stages string) (string, StoreRootRefusal) {
	if !filepath.IsAbs(folder) || identity.LocalPathContext(ctx, folder) != nil {
		return "", RootNotLocal
	}
	clean := filepath.Clean(folder)
	staged := false
	if stages != "" {
		stages = filepath.Clean(stages)
		if sameFolder(clean, stages) {
			return "", RootInsideState
		}
		staged = identity.Inside(clean, stages)
	}
	for _, s := range state {
		if s == "" {
			continue
		}
		if state := filepath.Clean(s); sameFolder(clean, state) || (identity.Inside(clean, state) && !staged) || identity.Inside(state, clean) {
			return "", RootInsideState
		}
	}
	h, err := fileid.Open(ctx, fileid.Self, clean, fileid.Options{Links: fileid.RefuseLinks})
	if err != nil {
		if info, statErr := os.Stat(clean); statErr == nil && info.IsDir() {
			return "", RootLink
		}
		return "", RootNotFolder
	}
	defer h.Close()
	info, err := h.File().Stat()
	if err != nil || !info.IsDir() {
		return "", RootNotFolder
	}
	if h.FileID().Durability() != fileid.Persistent {
		return "", RootVolatile
	}
	key, err := fileid.FileKeyOf(h.File())
	if err != nil {
		return "", RootNotFolder
	}
	return key, ""
}

// RecordedRootKey is the record name of one store's folder: a store keeps a
// file key per folder, so a folder chosen later is checked on its own.
func RecordedRootKey(store, folder string) string {
	return store + "\x00" + filepath.Clean(folder)
}

// StoreRootsKey is the configuration key naming the local folders OA keeps
// as stores, by store name.
const StoreRootsKey = storeconfig.StoreRootsKey

// ConfigKeys are the configuration keys inventoryd reads through the
// runtime's config service, which its registration lists in config_keys.
func ConfigKeys() []string { return storeconfig.ConfigKeys() }
