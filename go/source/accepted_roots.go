package source

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/openabstractions/abstraction-storage/go/layout"
)

// StoreRootRecordPath is the file in inventoryd's state folder that keeps
// each store folder's first accepted file key.
func StoreRootRecordPath(env Env) string {
	return filepath.Join(filepath.Dir(env.DigestRecordPath()), "store-roots.json")
}

// AcceptedStoreRoots is each folder of values, by store, as inventoryd
// accepts it, with the file key inventoryd recorded for it, or the key it
// has now when none is recorded yet: a refused folder (a link on its path,
// replaced, not local, inside or holding OA's state) is left out. The
// record is read and never written.
func AcceptedStoreRoots(ctx context.Context, env Env, p layout.Platform, values map[string]string) []ExtraRoot {
	recorded := map[string]string{}
	if b, err := os.ReadFile(StoreRootRecordPath(env)); err == nil {
		if json.Unmarshal(b, &recorded) != nil {
			recorded = map[string]string{}
		}
	}
	var out []ExtraRoot
	for _, root := range CheckStoreRoots(ctx, values, StoreRootsState(env, p), ModelStages(p), recorded) {
		if root.Refusal == "" {
			out = append(out, ExtraRoot{Store: root.Store, Path: root.Folder, ExpectedFileKey: root.FileKey})
		}
	}
	return out
}

// StoreRootsState is the folders a configured store root may neither be
// inside nor contain: inventoryd's own state, OA's provider and engine state
// under the account data folder, and OA's other state folders.
func StoreRootsState(env Env, p layout.Platform) []string {
	state := []string{filepath.Dir(env.DigestRecordPath())}
	if dir, err := layout.DefaultProviderStateRoot(); err == nil {
		state = append(state, filepath.Dir(dir))
	}
	if dir, err := layout.SetupConfig(); err == nil {
		state = append(state, filepath.Dir(dir))
	}
	return append(state, OAStateFolders(p)...)
}

// ModelStages is Setup's model stages folder on platform p, the one OA
// folder a store root may sit in: %LOCALAPPDATA%\oa\m on Windows and
// D/models on macOS and Linux.
func ModelStages(p layout.Platform) string {
	r, err := layout.Resolve(p)
	if err != nil {
		return ""
	}
	dir, err := r.PathBound(layout.ModelStages)
	if err != nil {
		return ""
	}
	return dir
}

// OAStateFolders lists OA's account and machine state folders on platform
// p, from the layout package. A folder the platform cannot answer is skipped.
func OAStateFolders(p layout.Platform) []string {
	var out []string
	add := func(dirs ...string) {
		for _, dir := range dirs {
			if dir != "" {
				out = append(out, dir)
			}
		}
	}
	if r, err := layout.Resolve(p); err == nil {
		add(r.Data, r.Runtime, r.Config, r.Cache, r.Logs, r.Install, r.Tmp, r.SocketsFallback(), r.Setup(), r.MCPGateway())
		for _, kind := range []layout.Kind{layout.EngineSockets, layout.GPUEngines, layout.GPUProviderState} {
			if dir, err := r.PathBound(kind); err == nil {
				add(dir)
			}
		}
	}
	if local, roaming, err := layout.WindowsAccountFolders(p); err == nil {
		add(layout.AccountStateRootNames(local, roaming)...)
	}
	if m, err := layout.ResolveMachine(p); err == nil {
		add(m.Root, m.State, platformDir(m.OldConfigFile))
	}
	return out
}

// platformDir names the folder of a path in the platform's own separators,
// without asking the host's filepath rules about another system's path.
func platformDir(p string) string {
	p = strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[:i]
	}
	return p
}
