package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/openabstractions/abstraction-identity/listen"
	storage "github.com/openabstractions/abstraction-storage/go"
	content "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"
	"github.com/openabstractions/abstraction-storage/go/layout"

	"github.com/openabstractions/abstraction-storage-over-local-stores/go/adapters/extra"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/internal/fixture"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/service"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/snapshot"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/source"
)

// This exercises the real serve command at an isolated endpoint. Its first
// expectation after replacing the catalogue fails on the load-once owner.
func TestInventorydPictureCatalogueReloadsWithoutRestart(t *testing.T) {
	home := pictureConfigContractHome(t)
	root := filepath.Join(home, "picture")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	initial, err := source.NewSetupInventoryRoot(root, source.SetupPictureStore)
	if err != nil {
		t.Fatal(err)
	}
	cfg := setupPictureTestConfig(t)
	old := writePictureCatalogue(t, cfg, initial, "before-catalogue", "old")
	client, _ := startPictureFixture(t, cfg, filepath.Dir(cfg))
	page := pictureFixtureSnapshot(t, client)
	requirePicturePin(t, page, "before-catalogue", old)

	newPin := writePictureCatalogue(t, cfg, initial, "after-catalogue", "new")
	page = pictureFixtureSnapshot(t, client)
	requirePicturePin(t, page, "after-catalogue", newPin)
	for _, row := range page.Manifests {
		for _, name := range row.Manifest.Names {
			if name.Name == "before-catalogue" {
				t.Fatal("the new observation still contains the previous catalogue model")
			}
		}
	}
}

func TestFixedPictureCatalogueStartsWithLegacyDecoder(t *testing.T) {
	for _, variant := range []string{"oversized", "repeated keys", "extra JSON"} {
		t.Run(variant, func(t *testing.T) {
			home := pictureConfigContractHome(t)
			cfg := setupPictureTestConfig(t)
			root, err := source.NewSetupInventoryRoot(home, source.SetupPictureStore)
			if err != nil {
				t.Fatal(err)
			}
			pin := writePictureCatalogue(t, cfg, root, "startup-model", "old")
			raw, err := os.ReadFile(cfg)
			if err != nil {
				t.Fatal(err)
			}
			switch variant {
			case "oversized":
				raw = append(raw, bytes.Repeat([]byte(" "), 1<<20)...)
			case "repeated keys":
				raw = append([]byte(`{"extra_roots": [],`), raw[1:]...)
			case "extra JSON":
				raw = append(raw, []byte("{}")...)
			}
			writePictureConfigContract(t, cfg, raw)
			client, _ := startPictureFixture(t, cfg, home)
			page := pictureFixtureSnapshot(t, client)
			requirePicturePin(t, page, "startup-model", pin)
			if len(page.Stores) != 1 || len(page.Stores[0].Errors) != 1 ||
				page.Stores[0].Errors[0].Kind != content.StoreErrorKindUnreadableConfiguration {
				t.Fatalf("first observation did not retain the legacy startup configuration: %+v", page.Stores)
			}
		})
	}
}

func TestInvalidFixedPictureCatalogueKeepsOrdinaryStartupRefusal(t *testing.T) {
	home := pictureConfigContractHome(t)
	cfg := setupPictureTestConfig(t)
	writePictureConfigContract(t, cfg, []byte("{"))
	var stdout, stderr bytes.Buffer
	endpoint := listen.Endpoint(fmt.Sprintf("oa-picture-invalid-config-%d", os.Getpid()))
	code := runServe([]string{"--endpoint", endpoint, "--config", cfg, "--config-roots-only", "--home", home},
		&stdout, &stderr, noEnv)
	if code != 2 || stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), "inventoryd serve: configuration: ") {
		t.Fatalf("invalid start returned %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}

func setupPictureTestConfig(t *testing.T) string {
	t.Helper()
	setup, err := layout.SetupConfig()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(setup, "picture-store")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "inventoryd.json")
}

func TestExplicitOrdinaryRootRetainsLegacyDecoder(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, "ordinary.json")
	raw := append([]byte(`{"extra_roots":[{"store":"ordinary","path":"chosen","holder":"operator"}]} {}`),
		bytes.Repeat([]byte(" "), 1<<20)...)
	if err := os.WriteFile(cfg, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := serveEnvironment(cfg, home, noEnv, true)
	if err != nil || pictureReloadPath(cfg, env.Config) != "" || len(env.Config.ExtraRoots) != 1 ||
		env.Config.ExtraRoots[0].Store != "ordinary" || env.Config.ExtraRoots[0].Holder != "operator" {
		t.Fatalf("ordinary explicit roots changed: config=%+v err=%v", env.Config, err)
	}
}

func TestPictureCatalogueInvalidReadsKeepRecordsAndReportTransitions(t *testing.T) {
	home := pictureConfigContractHome(t)
	root := filepath.Join(home, "picture")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	initial, err := source.NewSetupInventoryRoot(root, source.SetupPictureStore)
	if err != nil {
		t.Fatal(err)
	}
	cfg := setupPictureTestConfig(t)
	pin := writePictureCatalogue(t, cfg, initial, "last-good", "old")
	valid, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	client, log := startPictureFixture(t, cfg, filepath.Dir(cfg))
	requirePicturePin(t, pictureFixtureSnapshot(t, client), "last-good", pin)

	malformed := []struct {
		name string
		raw  []byte
	}{
		{"invalid", []byte("{")},
		{"trailing", append(bytes.Clone(valid), []byte("{}")...)},
		{"duplicate", append([]byte(`{"extra_roots": [],`), valid[1:]...)},
		{"duplicate Unicode fold", append([]byte(`{"extra_root\u017f": [],`), valid[1:]...)},
		{"too large", append(bytes.Clone(valid), bytes.Repeat([]byte(" "), 1<<20)...)},
	}
	for _, edit := range []struct {
		name   string
		change func(*source.Config)
	}{
		{"two roots", func(c *source.Config) { c.ExtraRoots = append(c.ExtraRoots, c.ExtraRoots[0]) }},
		{"other store", func(c *source.Config) { c.ExtraRoots[0].Store = "oa-catalogue" }},
		{"other path", func(c *source.Config) { c.ExtraRoots[0].Path = filepath.Join(home, "foreign") }},
		{"holder changed", func(c *source.Config) { c.ExtraRoots[0].Holder = "foreign" }},
		{"other settings", func(c *source.Config) { c.ComfyUI = []string{"foreign"} }},
		{"folder key changed", func(c *source.Config) { c.ExtraRoots[0].ExpectedFileKey = "wrong" }},
		{"bad pin", func(c *source.Config) { c.ExtraRoots[0].Files[0].SHA256 = "wrong" }},
		{"bad model", func(c *source.Config) { c.ExtraRoots[0].Models[0].Files = []string{"not-pinned"} }},
	} {
		var config source.Config
		if err := json.Unmarshal(valid, &config); err != nil {
			t.Fatal(err)
		}
		edit.change(&config)
		raw, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		malformed = append(malformed, struct {
			name string
			raw  []byte
		}{edit.name, raw})
	}
	assertUnreadable := func(t *testing.T) {
		t.Helper()
		page := pictureFixtureSnapshot(t, client)
		requirePicturePin(t, page, "last-good", pin)
		if len(page.Stores) != 1 || len(page.Stores[0].Errors) != 1 ||
			page.Stores[0].Errors[0].Kind != content.StoreErrorKindUnreadableConfiguration {
			t.Fatalf("unreadable picture config evidence: %+v", page.Stores)
		}
	}
	for _, bad := range malformed {
		t.Run(bad.name, func(t *testing.T) {
			if err := os.WriteFile(cfg, bad.raw, 0o600); err != nil {
				t.Fatal(err)
			}
			assertUnreadable(t)
		})
	}
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	assertUnreadable(t)
	if err := os.Mkdir(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	assertUnreadable(t)
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(initial.Path, initial.Path+"-previous"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(initial.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	reshaped, err := source.NewSetupInventoryRoot(initial.Path, source.SetupPictureStore)
	if err != nil || reshaped.ExpectedFileKey == initial.ExpectedFileKey {
		t.Fatalf("fixture did not produce a replacement directory identity: %v", err)
	}
	recovered := writePictureCatalogue(t, cfg, reshaped, "recovered", "new")
	page := pictureFixtureSnapshot(t, client)
	requirePicturePin(t, page, "recovered", recovered)
	if len(page.Stores) != 1 || len(page.Stores[0].Errors) != 0 {
		t.Fatalf("recovered picture config still reported an error: %+v", page.Stores)
	}
	if got := log(); strings.Count(got, "using the last good catalogue") != 1 ||
		strings.Count(got, "is readable again") != 1 || strings.Contains(got, filepath.Base(cfg)) ||
		strings.Contains(got, initial.Path) {
		t.Fatalf("configuration transitions repeated or exposed a path: %s", got)
	}
}

type pausedPictureAdapter struct {
	source.Adapter
	started, resume chan struct{}
	calls           int
}

func (a *pausedPictureAdapter) Discover(env source.Env) source.Discovery {
	out := a.Adapter.Discover(env)
	a.calls++
	if a.calls == 2 {
		close(a.started)
		<-a.resume
	}
	return out
}

func TestPictureCatalogueKeepsOneConfigurationThroughAStaleObservation(t *testing.T) {
	// The service wait is 100 ms and the Windows package ran in about one
	// second. Keep five seconds for the channel handoffs under load.
	const observationWait = 5 * time.Second

	home := pictureConfigContractHome(t)
	root := filepath.Join(home, "picture")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	initial, err := source.NewSetupInventoryRoot(root, source.SetupPictureStore)
	if err != nil {
		t.Fatal(err)
	}
	cfg := setupPictureTestConfig(t)
	pin := writePictureCatalogue(t, cfg, initial, "before-catalogue", "old")
	env, err := serveEnvironment(cfg, home, noEnv, true)
	cfgPath := pictureReloadPath(cfg, env.Config)
	if err != nil || cfgPath == "" {
		t.Fatalf("scope selection: %q %v", cfgPath, err)
	}
	adapter := &pausedPictureAdapter{Adapter: extra.New(), started: make(chan struct{}), resume: make(chan struct{})}
	unblocked := false
	t.Cleanup(func() {
		if !unblocked {
			close(adapter.resume)
		}
	})
	take := pictureStoreTake(t.Context(), env, cfgPath, adapter, &strings.Builder{})
	completed := make(chan snapshot.Result, 5)
	svc := service.New(func() snapshot.Result {
		result := take()
		completed <- result
		return result
	})
	svc.TakeWait = 100 * time.Millisecond
	first, err := svc.Snapshot("", service.MaxLimit)
	if err != nil {
		t.Fatal(err)
	}
	requirePicturePin(t, first, "before-catalogue", pin)
	<-completed
	type answer struct {
		page content.SourcePage
		err  error
	}
	stale := make(chan answer, 1)
	go func() {
		page, err := svc.Snapshot("", service.MaxLimit)
		stale <- answer{page, err}
	}()
	select {
	case <-adapter.started:
	case <-time.After(observationWait):
		t.Fatal("the second observation did not start")
	}
	newPin := writePictureCatalogue(t, cfg, initial, "after-catalogue", "new")
	prior := <-stale
	if prior.err != nil || len(prior.page.Stores) != 1 || len(prior.page.Stores[0].Errors) != 1 ||
		!strings.HasPrefix(prior.page.Stores[0].Errors[0].Detail, storage.StaleObservationError) {
		t.Fatalf("stale snapshot was not marked: %+v %v", prior.page.Stores, prior.err)
	}
	requirePicturePin(t, prior.page, "before-catalogue", pin)
	close(adapter.resume)
	unblocked = true
	select {
	case second := <-completed:
		requirePicturePin(t, second.Page, "before-catalogue", pin)
	case <-time.After(observationWait):
		t.Fatal("the original observation did not finish")
	}
	requirePicturePin(t, take().Page, "after-catalogue", newPin)
}

func TestPictureCatalogueNonSetupModesKeepTheirStartupConfiguration(t *testing.T) {
	for _, name := range []string{"without root restriction", "non-picture store", "other file"} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			store, options := source.SetupPictureStore, []string{"--config-roots-only=false"}
			if name == "non-picture store" {
				store, options = "oa-catalogue", nil
			}
			initial, err := source.NewSetupInventoryRoot(home, store)
			if err != nil {
				t.Fatal(err)
			}
			cfg := filepath.Join(initial.Path, "inventoryd.json")
			pin := writePictureCatalogue(t, cfg, initial, "before-catalogue", "old")
			client, _ := startPictureFixture(t, cfg, initial.Path, options...)
			requireStorePin(t, pictureFixtureSnapshot(t, client), store, "before-catalogue", pin)
			writePictureCatalogue(t, cfg, initial, "after-catalogue", "new")
			requireStorePin(t, pictureFixtureSnapshot(t, client), store, "before-catalogue", pin)
		})
	}
}

func writePictureCatalogue(t *testing.T, config string, root source.SetupInventoryRoot, name, body string) string {
	t.Helper()
	const member = "weights.safetensors"
	if err := os.WriteFile(filepath.Join(root.Path, member), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	root.Files = []source.PinnedFile{{Path: member, Size: int64(len(body)), SHA256: sum, Role: "weights"}}
	root.Models = []source.PinnedModel{{Name: name, Files: []string{member}}}
	raw, err := source.SetupInventoryRootConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return "sha256:" + sum
}

func startPictureFixture(t *testing.T, config, home string, options ...string) (*content.InventorySourceClient, func() string) {
	t.Helper()
	if runtime.GOOS == "darwin" {
		t.Skip("native Program peer evidence is unavailable")
	}
	tag := sha256.Sum256([]byte(config))
	endpoint := listen.Endpoint(fmt.Sprintf("oa-picture-reload-%d-%x", os.Getpid(), tag[:4]))
	args := append([]string{"inventoryd-picture-fixture", "serve", "--endpoint", endpoint, "--config", config,
		"--home", home, "--config-roots-only"}, options...)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := fixture.WaitContext(t, t.Context())
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, executable, args...)
	stderr, err := os.CreateTemp(t.TempDir(), "serve-*.log")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stderr.Close() })
	cmd.Stderr = stderr
	log := func() string {
		raw, err := os.ReadFile(stderr.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	ready := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if strings.HasPrefix(scanner.Text(), "inventoryd serving ") {
				ready <- true
				return
			}
		}
		ready <- false
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatalf("the isolated inventoryd serve command exited before listening: %s", log())
		}
	case <-ctx.Done():
		t.Fatal("the isolated inventoryd serve command did not listen")
	}
	// Each call ends with the child, at the test's wait deadline.
	return content.NewInventorySourceClient(listen.FrameClient{
		Endpoint: endpoint, MaxFrame: service.MaxFrameBytes,
	}.WithContext(ctx)), log
}

func pictureFixtureSnapshot(t *testing.T, client *content.InventorySourceClient) content.SourcePage {
	t.Helper()
	page, err := client.Snapshot("", service.MaxLimit)
	if err != nil || page.Outcome != content.SourcePageOutcomePage || !page.Complete {
		t.Fatalf("snapshot: %+v %v", page, err)
	}
	return page
}

func requirePicturePin(t *testing.T, page content.SourcePage, model, pin string) {
	t.Helper()
	requireStorePin(t, page, source.SetupPictureStore, model, pin)
}

func requireStorePin(t *testing.T, page content.SourcePage, store, model, pin string) {
	t.Helper()
	for _, row := range page.Manifests {
		for _, name := range row.Manifest.Names {
			if name.Name != model || name.Scheme != store {
				continue
			}
			entries := row.Manifest.Entries
			if len(entries) == 1 && entries[0].Locator == "weights.safetensors" &&
				entries[0].Digest == pin && entries[0].Size == 3 && entries[0].Evidence == content.EvidenceHashed {
				return
			}
		}
	}
	t.Fatalf("the picture store did not report model %s at the exact catalogue pin %s", model, pin)
}
