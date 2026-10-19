package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/openabstractions/abstraction-storage-over-local-stores/go/internal/fixture"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/source"
	"github.com/openabstractions/abstraction-storage/go/layout"
)

// TestOAStateFoldersCoverEveryStateFolder checks that the folders a store
// root may neither be inside nor contain name every OA state folder from
// the layout package on Windows, macOS and Linux, and leave out Setup's
// model stages.
func TestOAStateFoldersCoverEveryStateFolder(t *testing.T) {
	env := func(vars map[string]string) func(string) string {
		return func(name string) string { return vars[name] }
	}
	known := map[string]string{
		"LocalAppData":   `C:\Users\p\AppData\Local`,
		"RoamingAppData": `C:\Users\p\AppData\Roaming`,
		"ProgramData":    `C:\ProgramData`,
	}
	windows := layout.Platform{GOOS: "windows",
		Known: func(name string) (string, error) {
			if v, ok := known[name]; ok {
				return v, nil
			}
			return "", errors.New("unknown")
		},
		Temp:    func() (string, error) { return `C:\Users\p\AppData\Local\Temp`, nil },
		Profile: func() (string, error) { return "", nil },
	}
	darwin := layout.Platform{GOOS: "darwin", UID: 501, Getenv: env(map[string]string{"HOME": "/Users/p", "TMPDIR": "/var/folders/x/T/"})}
	linux := layout.Platform{GOOS: "linux", UID: 1000, Getenv: env(map[string]string{"HOME": "/home/p"})}
	for _, tc := range []struct {
		name    string
		p       layout.Platform
		want    []string
		without []string
		stages  string
	}{
		{"windows", windows, []string{
			`C:\Users\p\AppData\Local\openabstractions\runtime-v1`,
			`C:\Users\p\AppData\Local\openabstractions\config`,
			`C:\Users\p\AppData\Local\openabstractions\cache`,
			`C:\Users\p\AppData\Local\openabstractions\logs`,
			`C:\Users\p\AppData\Local\oa\s`,
			`C:\Users\p\AppData\Local\oa\e`,
			`C:\Users\p\AppData\Local\oa\p`,
			`C:\Users\p\AppData\Local\Temp\openabstractions`,
			`C:\Users\p\AppData\Local\openabstractions`,
			`C:\Users\p\AppData\Roaming\abstraction`,
			`C:\Users\p\AppData\Roaming\OpenAbstractions`,
			`C:\Users\p\AppData\Roaming\Abstraction Panel`,
			`C:\ProgramData\openabstractions`,
			`C:\ProgramData\abstraction`,
		}, []string{`C:\Users\p\AppData\Local\oa\m`, `C:\Users\p\AppData\Local\oa`}, `C:\Users\p\AppData\Local\oa\m`},
		{"darwin", darwin, []string{
			"/Users/p/Library/Application Support/openabstractions/runtime-v1",
			"/Users/p/Library/Application Support/openabstractions/config",
			"/Users/p/Library/Caches/openabstractions",
			"/Users/p/Library/Logs/openabstractions",
			"/Users/p/Library/Application Support/openabstractions/install",
			"/Users/p/Library/Application Support/openabstractions",
			"/Users/p/Library/Application Support/openabstractions/engines",
			"/Users/p/Library/Application Support/openabstractions/provider-data",
			"/Users/p/Library/Application Support/openabstractions/setup",
			"/Users/p/Library/Application Support/openabstractions/mcp-gateway",
			"/var/folders/x/T/oa",
			"/var/folders/x/T/openabstractions",
			"/tmp/oa-501",
			"/Library/Application Support/openabstractions",
		}, []string{"/Users/p/Library/Application Support/openabstractions/models"}, "/Users/p/Library/Application Support/openabstractions/models"},
		{"linux", linux, []string{
			"/home/p/.local/share/openabstractions/runtime-v1",
			"/home/p/.config/openabstractions",
			"/home/p/.cache/openabstractions",
			"/home/p/.local/state/log/openabstractions",
			"/home/p/.local/share/openabstractions/install",
			"/home/p/.local/share/openabstractions",
			"/var/tmp/openabstractions-1000",
			"/tmp/oa-1000",
			"/home/p/.local/share/openabstractions/engines",
			"/home/p/.local/share/openabstractions/provider-data",
			"/home/p/.local/share/openabstractions/setup",
			"/home/p/.local/share/openabstractions/mcp-gateway",
			"/etc/openabstractions",
			"/var/lib/openabstractions",
		}, []string{"/home/p/.local/share/openabstractions/models"}, "/home/p/.local/share/openabstractions/models"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := source.OAStateFolders(tc.p)
			if stages := source.ModelStages(tc.p); stages != tc.stages {
				t.Errorf("model stages %q, want %q", stages, tc.stages)
			}
			for _, want := range tc.want {
				if !slices.Contains(got, want) {
					t.Errorf("missing %s in %q", want, got)
				}
			}
			for _, not := range tc.without {
				if slices.Contains(got, not) {
					t.Errorf("%s listed in %q", not, got)
				}
			}
		})
	}
}

// TestWatchedRootsIncludeAcceptedFolders checks that a store root accepted
// at a folder the configuration file does not name is watched, and that a
// refused root is not.
func TestWatchedRootsIncludeAcceptedFolders(t *testing.T) {
	home, state, parent := t.TempDir(), t.TempDir(), t.TempDir()
	accepted, refused := filepath.Join(parent, "accepted"), filepath.Join(state, "inside")
	for _, dir := range []string{accepted, refused} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	roots := &storeRoots{record: filepath.Join(state, "store-roots.json"), state: []string{state},
		serves: map[string]bool{"tank": true, "pool": true}}
	if err := readStoreRoots(t.Context(), storeRootsReader{values: map[string]string{"tank": accepted, "pool": refused}}, roots); err != nil {
		t.Fatal(err)
	}
	env := fixture.Env(home, nil)
	env.Config = source.Config{ExtraRoots: []source.ExtraRoot{{Store: "tank", Path: filepath.Join(parent, "written")}}}
	got := watchedRoots(env, roots)
	if !slices.Contains(got, accepted) || !slices.Contains(got, env.Expand(filepath.Join(parent, "written"))) {
		t.Fatalf("watched %q", got)
	}
	if slices.Contains(got, refused) {
		t.Fatalf("refused root watched: %q", got)
	}
}

// TestStoreRootsBesideTheDataFolder checks the rule on a POSIX-shaped data
// folder D: a root that is a state folder, holds D, sits in D/engines,
// names D through "..", is the model stages folder itself or is a link to a
// stage is refused, and a root below the model stages folder D/models is
// accepted.
func TestStoreRootsBesideTheDataFolder(t *testing.T) {
	parent := t.TempDir()
	data := filepath.Join(parent, "openabstractions")
	stages := filepath.Join(data, "models")
	enginesRoot := filepath.Join(data, "engines")
	engines, stage := filepath.Join(enginesRoot, "x"), filepath.Join(stages, "stage")
	for _, dir := range []string{engines, stage} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	roots := map[string]string{"d": data, "d-engines": enginesRoot, "parent": parent, "engines": engines,
		"dotdot": filepath.Join(stage, "..", ".."), "stages": stages, "stage": stage}
	want := map[string]source.StoreRootRefusal{"d": source.RootInsideState, "d-engines": source.RootInsideState,
		"parent": source.RootInsideState, "engines": source.RootInsideState, "dotdot": source.RootInsideState,
		"stages": source.RootInsideState, "stage": ""}
	link := filepath.Join(stages, "linked")
	if os.Symlink(stage, link) == nil {
		roots["linked"], want["linked"] = link, source.RootLink
	}
	got := map[string]source.StoreRootRefusal{}
	for _, r := range source.CheckStoreRoots(t.Context(), roots, []string{data, enginesRoot}, stages, map[string]string{}) {
		got[r.Store] = r.Refusal
	}
	for store, refusal := range want {
		if got[store] != refusal {
			t.Errorf("%s: refusal %q, want %q", store, got[store], refusal)
		}
	}
}
