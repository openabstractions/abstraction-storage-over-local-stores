package extra_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	identity "github.com/openabstractions/abstraction-identity"

	"github.com/openabstractions/abstraction-storage-over-local-stores/go/adapters/extra"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/internal/fixture"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/source"
)

// pictureStoreListsFromRecords reads the picture store document the release
// wrote (testdata, copied from monitor's, printed from that release's code) over a folder
// holding every catalogue file at its pinned size, and lists every catalogue
// model as one complete manifest. The files are sparse: the listing takes
// Setup's pinned digests and reads no content.
func pictureStoreListsFromRecords(t *testing.T, release string) {
	raw, err := os.ReadFile(filepath.Join("testdata", "picture-store-history", release+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var history struct {
		Document string `json:"document"`
	}
	if err := json.Unmarshal(raw, &history); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	root := filepath.Join(home, "OA", "m", "pt")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := identity.FileKey(root)
	if err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b[1 : len(b)-1]) }
	document := filepath.Join(home, "inventoryd.json")
	written := strings.NewReplacer("{root}", quote(root), "{key}", quote(key)).Replace(history.Document)
	if err := os.WriteFile(document, []byte(written), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := source.LoadConfig(document)
	if err != nil || len(config.ExtraRoots) != 1 {
		t.Fatalf("the %s document: %v", release, err)
	}
	var want []string
	for _, m := range config.ExtraRoots[0].Models {
		want = append(want, m.Name)
	}
	for _, f := range config.ExtraRoots[0].Files {
		full := filepath.Join(root, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		makeSparse(t, full, f.Size)
	}
	env := fixture.Env(home, nil)
	env.Digests = nil
	env.Config = config
	adapter := extra.New()
	discovery := adapter.Discover(env)
	if len(discovery.Stores) != 1 || discovery.Stores[0].Name != source.SetupPictureStore || len(discovery.Stores[0].Errors) != 0 {
		t.Fatalf("picture store: %+v", discovery)
	}
	var got []string
	for _, m := range adapter.Observe(discovery.Stores[0], env).Manifests {
		if len(m.Manifest.Names) == 1 && m.Manifest.Names[0].Scheme == source.SetupPictureStore {
			got = append(got, m.Manifest.Names[0].Name)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Fatalf("the %s store lists %v, want %v", release, got, want)
	}
}

func TestPictureStoreListsFrom090Records(t *testing.T) { pictureStoreListsFromRecords(t, "090") }

func TestPictureStoreListsFromPreview4Records(t *testing.T) {
	pictureStoreListsFromRecords(t, "preview4")
}
