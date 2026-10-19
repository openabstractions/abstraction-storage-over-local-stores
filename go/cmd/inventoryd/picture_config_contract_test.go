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
	"slices"
	"strings"
	"testing"

	"github.com/openabstractions/abstraction-identity/listen"
	content "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"
	"github.com/openabstractions/abstraction-storage/go/layout"

	"github.com/openabstractions/abstraction-storage-over-local-stores/go/internal/fixture"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/internal/personfolders"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/service"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/source"
)

const pictureConfigChild = "OA_TEST_PICTURE_CONFIG_SERVE"

func TestPictureConfigServeChild(t *testing.T) {
	if os.Getenv(pictureConfigChild) != "1" {
		return
	}
	index := slices.Index(os.Args, "--")
	if index < 0 {
		t.Fatal("missing isolated serve arguments")
	}
	os.Exit(run(os.Args[index+1:], os.Stdout, os.Stderr, os.Getenv))
}

// Both values are accepted by the existing CLI loader and served unchanged.
// The strict-start regression refuses each before opening an endpoint.
func TestInventorydPictureConfigStartKeepsLegacyAcceptedRoots(t *testing.T) {
	for _, test := range []struct {
		name  string
		roots []string
		large bool
	}{
		{"unrelated first JSON value over the reload limit", []string{"ordinary"}, true},
		{"several roots including picture outside Setup", []string{"oa-picture", "ordinary"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := pictureConfigContractHome(t)
			var config source.Config
			for i, store := range test.roots {
				root := filepath.Join(home, fmt.Sprintf("models-%d", i))
				if err := os.Mkdir(root, 0o700); err != nil {
					t.Fatal(err)
				}
				config.ExtraRoots = append(config.ExtraRoots, source.ExtraRoot{Store: store, Path: root})
			}
			raw, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			if test.large {
				raw = append(append([]byte("{"), bytes.Repeat([]byte(" "), 1<<20)...), raw[1:]...)
			}
			file := filepath.Join(home, "operator.json")
			writePictureConfigContract(t, file, raw)
			page := observePictureConfigContract(t, startPictureConfigContract(t, home, "--config", file, "--config-roots-only"))
			var stores []string
			for _, store := range page.Stores {
				stores = append(stores, store.Name)
			}
			want := slices.Clone(test.roots)
			slices.Sort(want)
			slices.Sort(stores)
			if !slices.Equal(stores, want) {
				t.Fatalf("served stores %v, want %v", stores, want)
			}
		})
	}
}

func TestInventorydReloadsTheFixedPictureConfigWithoutRestart(t *testing.T) {
	home := pictureConfigContractHome(t)
	setup, err := layout.SetupConfig()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(setup, "picture-store", "inventoryd.json")
	rootPath := filepath.Join(home, "pictures")
	if err := os.MkdirAll(rootPath, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := source.NewSetupInventoryRoot(rootPath, source.SetupPictureStore)
	if err != nil {
		t.Fatal(err)
	}
	const member = "weight.safetensors"
	weight := []byte("inert")
	if err := os.WriteFile(filepath.Join(rootPath, member), weight, 0o600); err != nil {
		t.Fatal(err)
	}
	root.Files = []source.PinnedFile{{Path: member, Size: int64(len(weight)), SHA256: fmt.Sprintf("%x", sha256.Sum256(weight)), Role: "weights"}}
	update := func(name string) {
		root.Models = []source.PinnedModel{{Name: name, Files: []string{member}}}
		raw, err := source.SetupInventoryRootConfig(root)
		if err != nil {
			t.Fatal(err)
		}
		writePictureConfigContract(t, file, raw)
	}
	models := func(client *content.InventorySourceClient) []string {
		var out []string
		for _, row := range observePictureConfigContract(t, client).Manifests {
			for _, name := range row.Manifest.Names {
				if name.Scheme == source.SetupPictureStore {
					out = append(out, name.Name)
				}
			}
		}
		return out
	}
	update("old-model")
	client := startPictureConfigContract(t, home, "--config", file, "--config-roots-only")
	if got := models(client); !slices.Equal(got, []string{"old-model"}) {
		t.Fatalf("startup models %v", got)
	}
	update("new-model")
	if got := models(client); !slices.Equal(got, []string{"new-model"}) {
		t.Fatalf("same process after config replacement: %v", got)
	}
}

func TestInventorydConfigFromEnvironmentKeepsStartupCatalogue(t *testing.T) {
	home := pictureConfigContractHome(t)
	file := setupPictureTestConfig(t)
	t.Setenv("INVENTORYD_CONFIG", file)
	root, err := source.NewSetupInventoryRoot(home, source.SetupPictureStore)
	if err != nil {
		t.Fatal(err)
	}
	pin := writePictureCatalogue(t, file, root, "startup-model", "old")
	client := startPictureConfigContract(t, home, "--config-roots-only")
	requirePicturePin(t, observePictureConfigContract(t, client), "startup-model", pin)
	writePictureCatalogue(t, file, root, "new-model", "new")
	requirePicturePin(t, observePictureConfigContract(t, client), "startup-model", pin)
}

func TestPictureReloadScopeUsesSetupNameAndOnePictureRoot(t *testing.T) {
	pictureConfigContractHome(t)
	fixed := setupPictureTestConfig(t)
	root := source.ExtraRoot{Store: source.SetupPictureStore}
	initial := source.Config{ExtraRoots: []source.ExtraRoot{root}}
	if got := pictureReloadPath(fixed, initial); got == "" {
		t.Fatal("the fixed Setup picture config did not select reload")
	}
	if runtime.GOOS == "windows" {
		alternate := filepath.Join(filepath.Dir(fixed), "INVENTORYD.JSON")
		if got := pictureReloadPath(alternate, initial); got == "" {
			t.Fatal("equivalent Windows spelling did not select reload")
		}
	}
	for _, roots := range [][]source.ExtraRoot{nil, {root, {Store: "ordinary"}}, {{Store: "ordinary"}}} {
		if got := pictureReloadPath(fixed, source.Config{ExtraRoots: roots}); got != "" {
			t.Fatal("another root set selected reload")
		}
	}
	if got := pictureReloadPath(filepath.Join(t.TempDir(), "inventoryd.json"), initial); got != "" {
		t.Fatal("a different file selected reload")
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("APPDATA", "")
	if got := pictureReloadPath(fixed, initial); got != "" {
		t.Fatal("reload was enabled without an account Setup folder")
	}
}

func pictureConfigContractHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if err := personfolders.Under(home, t.Setenv); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INVENTORYD_CONFIG", "")
	t.Setenv("ABSTRACTION_MODEL_ROOTS", "")
	return home
}

func writePictureConfigContract(t *testing.T, file string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func startPictureConfigContract(t *testing.T, home string, options ...string) *content.InventorySourceClient {
	t.Helper()
	if runtime.GOOS == "darwin" {
		t.Skip("native Program peer evidence is unavailable")
	}
	tag := sha256.Sum256([]byte(home))
	endpoint := listen.Endpoint(fmt.Sprintf("oa-picture-config-%d-%x", os.Getpid(), tag[:4]))
	args := append([]string{"-test.run=^TestPictureConfigServeChild$", "--", "serve", "--endpoint", endpoint, "--home", home}, options...)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := fixture.WaitContext(t, t.Context())
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env = append(os.Environ(), pictureConfigChild+"=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	var waitErr error
	linesDone := make(chan struct{})
	ready := make(chan struct{})
	go func() {
		defer close(linesDone)
		scanner := bufio.NewScanner(stdout)
		started := false
		for scanner.Scan() {
			if !started && strings.HasPrefix(scanner.Text(), "inventoryd serving ") {
				close(ready)
				started = true
			}
		}
	}()
	go func() {
		<-linesDone
		waitErr = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() { cancel(); <-exited })
	select {
	case <-ready:
	case <-exited:
		t.Fatalf("inventoryd stopped before serving: %v: %s", waitErr, stderr.String())
	case <-ctx.Done():
		t.Fatal("inventoryd did not listen")
	}
	// Each call ends with the child, at the test's wait deadline.
	return content.NewInventorySourceClient(listen.FrameClient{Endpoint: endpoint, MaxFrame: service.MaxFrameBytes}.WithContext(ctx))
}

func observePictureConfigContract(t *testing.T, client *content.InventorySourceClient) content.SourcePage {
	t.Helper()
	page, err := client.Snapshot("", service.MaxLimit)
	if err != nil || page.Outcome != content.SourcePageOutcomePage || !page.Complete {
		t.Fatalf("inventory snapshot: %+v, %v", page, err)
	}
	return page
}
