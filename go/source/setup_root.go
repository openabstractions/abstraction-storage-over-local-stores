package source

import (
	"errors"
	"github.com/openabstractions/abstraction-storage/go/storeconfig"
	"os"
	"path/filepath"
	"strings"

	identity "github.com/openabstractions/abstraction-identity"
)

// SetupInventoryRoot pins one Setup-approved local directory to a reserved
// inventory store. Store/provider registration and collision checks remain
// with the caller that owns the runtime declaration.
type SetupInventoryRoot = storeconfig.SetupStoreRoot

// SetupPictureStore is the reserved store of OA's own picture model folder,
// where Setup stages every picture model it places.
const SetupPictureStore = storeconfig.SetupPictureStore

// NewSetupInventoryRoot accepts only the fixed catalogue store, the fixed
// picture store or the identity-derived ModelHost chat-store namespace. It resolves the selected
// directory and records its filesystem identity for later validation.
func NewSetupInventoryRoot(path, store string) (SetupInventoryRoot, error) {
	if !storeconfig.SetupStore(store) || strings.TrimSpace(path) == "" || !filepath.IsAbs(path) {
		return SetupInventoryRoot{}, errors.New("choose an absolute local folder and a reserved Setup inventory store")
	}
	if err := identity.LocalPath(path); err != nil {
		return SetupInventoryRoot{}, errors.New("choose a folder on a local drive, not a network or device path")
	}
	resolved, err := filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return SetupInventoryRoot{}, errors.New("that folder cannot be opened")
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil || !filepath.IsAbs(resolved) {
		return SetupInventoryRoot{}, errors.New("that folder does not resolve to an absolute local path")
	}
	if err := identity.LocalPath(resolved); err != nil {
		return SetupInventoryRoot{}, errors.New("that folder resolves to a network or device path")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return SetupInventoryRoot{}, errors.New("choose an existing folder")
	}
	fileKey, err := identity.FileKey(resolved)
	if err != nil {
		return SetupInventoryRoot{}, errors.New("that folder's local identity cannot be read")
	}
	if strings.HasPrefix(store, "oa-chat-") && storeconfig.ChatStore(fileKey) != store {
		return SetupInventoryRoot{}, errors.New("the selected folder does not match its identity-derived store")
	}
	return SetupInventoryRoot{Store: store, Path: resolved, ExpectedFileKey: fileKey}, nil
}

// SetupInventoryRootConfig emits an inventoryd config for exactly one
// selected root. It refuses a directory replacement between approval and
// configuration write and never inherits ambient roots.
func SetupInventoryRootConfig(root SetupInventoryRoot) ([]byte, error) {
	if err := validateSetupInventoryRoot(root); err != nil {
		return nil, err
	}
	return storeconfig.SetupStoreDocument{ExtraRoots: []storeconfig.SetupStoreRoot{root}}.Encode()
}

// validateSetupInventoryRoot checks the catalogue and the currently selected
// local directory before either writing or accepting a Setup configuration.
func validateSetupInventoryRoot(root SetupInventoryRoot) error {
	if err := (storeconfig.SetupStoreDocument{ExtraRoots: []storeconfig.SetupStoreRoot{root}}).Validate(); err != nil {
		return err
	}
	current, err := NewSetupInventoryRoot(root.Path, root.Store)
	if err != nil {
		if strings.HasPrefix(root.Store, "oa-chat-") && strings.Contains(err.Error(), "identity-derived store") {
			return errors.New("the selected folder identity changed; select it again")
		}
		return err
	}
	if current.Path != root.Path || current.ExpectedFileKey != root.ExpectedFileKey {
		return errors.New("the selected folder identity changed; select it again")
	}
	return nil
}

func setupInventoryStore(store string) bool { return storeconfig.SetupStore(store) }
