// Command inventoryd is the first abstraction.storage/inventory-source@1
// provider. It reads every model store it knows on this machine and reports
// what each holds and which program's own index says it uses each thing.
// `inventoryd serve` answers Describe, Snapshot, Observe and Verify on the
// shared identity-bound transport for the runtime service; `inventoryd
// snapshot --json` prints the same records as a provider diagnostic.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"

	configclient "github.com/openabstractions/abstraction-config/go/client"
	"github.com/openabstractions/abstraction-facade/go-core/bootstrap"
	"github.com/openabstractions/abstraction-facade/go-core/crashoutput"
	"github.com/openabstractions/abstraction-identity/fileid"
	"github.com/openabstractions/abstraction-identity/listen"
	"github.com/openabstractions/abstraction-provider-kit/go/providerhost"
	"github.com/openabstractions/abstraction-storage/go/layout"

	"github.com/openabstractions/abstraction-storage-over-local-stores/go/adapters/extra"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/service"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/snapshot"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/source"
)

const configHelp = `Configuration (--config FILE, or the file $INVENTORYD_CONFIG names) is JSON
naming stores that have no fixed location. Every key is optional and unknown
keys are refused:
  {
    "comfyui":          ["C:/ComfyUI"],
    "swarmui":          ["D:/SwarmUI"],
    "stability_matrix": ["D:/StabilityMatrix/Data"],
    "pinokio":          ["C:/pinokio"],
    "fastflowlm":       ["D:/flm/models"],
    "extra_roots":      [{"store": "tank", "path": "E:/models", "holder": "", "expected_file_key": ""}]
  }
  comfyui           ComfyUI installation directories (holding main.py and models/)
  swarmui           SwarmUI installation directories (holding Data/Settings.fds)
  stability_matrix  Stability Matrix portable library directories (holding settings.json)
  pinokio           Pinokio home directories beside the one ~/.pinokio names
  fastflowlm        FastFlowLM model directories chosen at installation
  extra_roots       directories on this machine the operator names as stores;
                    holder, when set, is the program the operator says uses one;
                    expected_file_key, when set, prevents reading a replacement folder;
                    files, Setup's own stores only, lists each catalogue file by
                    path, size, sha256 and role: a file at that path and size
                    is reported by that digest as hashed, without being read;
                    models names each catalogue model by its files, and one
                    whose files are all present is one model manifest
ABSTRACTION_MODEL_ROOTS ("store=dir" entries separated by the platform list
separator) adds roots as well. A network share or another machine's store is
never a store: the source runs where the store is.
serve --config-roots-only discovers only extra_roots and refuses to scan if an
extra_roots entry's optional expected_file_key no longer names that directory.
`

const usage = `inventoryd reads every model store it knows on this machine and reports what
it holds and which program's own index says it uses each thing. It reads
directory listings, sizes, modification times, the programs' index files, and
the key-value header of each GGUF weight file, which names the model the
weights are, and the central directory of each zip in an operator-named root.
Snapshot and serve read no tensor. serve hashes a weights file its store
names by no SHA-256 only when a caller's Verify names its manifest (LS-13),
on a local volume, at background priority; and a file in ASUS's AI model
folders whose path and size match a pinned public release and that
SYSTEM,
Administrators or TrustedInstaller owns with no other account able to
change it. Each is hashed once, in the background, and its digest kept with
the file's size, time and file ID in a folder private to this account,
%LOCALAPPDATA%\OpenAbstractions\providers\inventoryd\digests.json; a change
to any of them hashes it again. serve reports such a file as pending until
its hash ends; snapshot waits for the hashes it started and reads again.
Only containers --hash hashes anything else, within the allowance its
caller names. No command writes, moves or
deletes anything in any store.

Usage:
  inventoryd serve --endpoint NAME [--config FILE] [--home DIR] [--ignore-environment-roots] [--config-roots-only]
  inventoryd snapshot --json [--config FILE] [--home DIR]
  inventoryd containers --json [--hash BYTES] [--loose DIR]... ZIP...
  inventoryd help

Commands:
  serve      answer abstraction.storage/inventory-source@1 (Describe, Snapshot,
             Observe, Verify) on the identity-bound local endpoint NAME, for
             callers of this account, until interrupted
  snapshot   print what the source would report, once, as JSON on stdout: a
             provider diagnostic, never an application interface
  containers read zip containers by their central directories, and with
             --hash hash their weight members within a byte allowance and find
             loose copies: the one explicit, bounded hashing this provider
             does (see inventoryd containers --help)
  help       print this help (also -h, --help, or no arguments)

Options:
  Endpoint shortcuts use [a-z0-9-]+. Absolute paths and full named pipes are
  used verbatim. Other short spellings (dot, underscore, uppercase, spaces)
  are no longer shortcuts; use the runtime-assigned explicit endpoint path.
  --endpoint NAME  local endpoint name; the platform endpoint is
                   \\.\pipe\openabstractions-user-<SID>-NAME on Windows and a socket in a
                   per-account directory elsewhere
  --config FILE    operator configuration, JSON; default $INVENTORYD_CONFIG
  --home DIR       read this directory as the user's home instead of the real one
  --ignore-environment-roots
                   ignore ABSTRACTION_MODEL_ROOTS in the operator-named-root adapter
  --config-roots-only
                   discover only operator-named extra_roots; skip all default
                   adapters and ABSTRACTION_MODEL_ROOTS for this provider process
  --json           print JSON (snapshot's only output format; required)

Stores: Ollama, Hugging Face hub cache (with Lemonade's registry and
user_models.json), LM Studio, ComfyUI (with extra_model_paths.yaml),
FastFlowLM, Jan, Stability Matrix, Pinokio, SwarmUI, operator-named roots
and ASUS's AI model folders (%ProgramData%\ASUS\AICreator, MuseTree's, and
LLMServer\models and WhisperRecorder\models), which list only the files
that are a pinned public release byte for byte.

` + configHelp

const snapshotUsage = `Usage: inventoryd snapshot --json [--config FILE] [--home DIR]

  --json          print JSON (the only output format; required)
  --config FILE   operator configuration, JSON; default $INVENTORYD_CONFIG
  --home DIR      read this directory as the user's home instead of the real one

The output holds "source" (Describe's SourceDescription) and "page" (one
complete Snapshot SourcePage) in the contract's encoding, with per-store
totals and the configuration claims behind cross-program holds.

` + configHelp

const serveUsage = `Usage: inventoryd serve --endpoint NAME [--config FILE] [--home DIR] [--ignore-environment-roots] [--config-roots-only]

  --endpoint NAME  local endpoint name (required)
  --config FILE    operator configuration, JSON; default $INVENTORYD_CONFIG
  --home DIR       read this directory as the user's home instead of the real one
  --ignore-environment-roots
                   ignore ABSTRACTION_MODEL_ROOTS in the operator-named-root adapter
  --config-roots-only
                   discover only operator-named extra_roots; skip all default
                   adapters and ABSTRACTION_MODEL_ROOTS for this provider process

Serves abstraction.storage/inventory-source@1 for callers of this account
until interrupted. Registration with the platform and designation by the
runtime's rights are separate steps this command does not perform.

` + configHelp

func main() {
	// The runtime that launched this provider names a crash output file
	// and reads it after an exit (logging LOG-S18).
	//unchecked: crash capture is diagnostics; the provider runs without it
	_ = crashoutput.CrashOutputFromEnvironment()
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if len(args) == 0 {
		//unchecked: CLI output; the process exit code, not a returned error, already reports the outcome
		fmt.Fprint(stdout, usage)
		return 0
	}
	switch args[0] {
	case "help", "-h", "--help", "-help":
		//unchecked: CLI output; the process exit code, not a returned error, already reports the outcome
		fmt.Fprint(stdout, usage)
		return 0
	case "snapshot":
		return runSnapshot(args[1:], stdout, stderr, getenv)
	case "serve":
		return runServe(args[1:], stdout, stderr, getenv)
	case "containers":
		return runContainers(args[1:], stdout, stderr)
	}
	//unchecked: CLI output; the process exit code, not a returned error, already reports the outcome
	fmt.Fprintf(stderr, "inventoryd: unknown command %q\n\n%s", args[0], usage)
	return 2
}

func wantsHelp(args []string) bool {
	for _, a := range args {
		if a == "-h" || a == "--help" || a == "-help" {
			return true
		}
	}
	return false
}

// environment reads the configuration and home every command shares.
func environment(config, home string, getenv func(string) string) (source.Env, error) {
	cfg, err := source.LoadConfig(config)
	if err != nil {
		return source.Env{}, fmt.Errorf("configuration: %w", err)
	}
	env := source.Env{GOOS: runtime.GOOS, Getenv: getenv, Config: cfg, Home: home}
	if env.Home == "" {
		env.Home = userHome(getenv)
	}
	if env.Home == "" {
		return source.Env{}, fmt.Errorf("no home directory; pass --home")
	}
	env.Digests = source.NewDigests(env.DigestRecordPath())
	// A GGUF's header names its architecture and the context it was trained
	// for (descriptor@1 MODEL-C2): the model host's allowlist and the
	// router's offer read both. One read per held-file stamp, of the header
	// alone.
	env.Headers = source.NewHeaders()
	return env, nil
}

func serveEnvironment(config, home string, getenv func(string) string, ignoreEnvironmentRoots bool) (source.Env, error) {
	env, err := environment(config, home, getenv)
	if err != nil {
		return source.Env{}, err
	}
	env.IgnoreEnvironmentRoots = ignoreEnvironmentRoots
	return env, nil
}

func serveAdapters(configRootsOnly bool) []source.Adapter {
	if configRootsOnly {
		return []source.Adapter{extra.New()}
	}
	return snapshot.Adapters()
}

func runSnapshot(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if wantsHelp(args) {
		//unchecked: CLI output; the process exit code, not a returned error, already reports the outcome
		fmt.Fprint(stdout, snapshotUsage)
		return 0
	}
	fs := flag.NewFlagSet("snapshot", flag.ContinueOnError)
	fs.SetOutput(stderr)
	//unchecked: usage text on a help/error path; a failed write to stderr has nothing further to report
	fs.Usage = func() { fmt.Fprint(stderr, snapshotUsage) }
	asJSON := fs.Bool("json", false, "")
	config := fs.String("config", getenv("INVENTORYD_CONFIG"), "")
	home := fs.String("home", "", "")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*asJSON {
		//unchecked: CLI output; the process exit code, not a returned error, already reports the outcome
		fmt.Fprint(stderr, "inventoryd snapshot: --json is required\n\n"+snapshotUsage)
		return 2
	}
	env, err := environment(*config, *home, getenv)
	if err != nil {
		//unchecked: CLI output; the process exit code, not a returned error, already reports the outcome
		fmt.Fprintf(stderr, "inventoryd snapshot: %v\n", err)
		return 2
	}
	r := snapshot.Take(env, snapshot.Adapters())
	// A pinned candidate is hashed in the background (LS-12); this one-shot
	// diagnostic waits for those hashes and reads again, so its output names
	// what it hashed. serve never waits.
	if env.Digests.Wait() {
		r = snapshot.Take(env, snapshot.Adapters())
	}
	b, err := r.JSON()
	if err != nil {
		//unchecked: CLI output; the process exit code, not a returned error, already reports the outcome
		fmt.Fprintf(stderr, "inventoryd snapshot: %v\n", err)
		return 1
	}
	//unchecked: CLI output; the process exit code, not a returned error, already reports the outcome
	stdout.Write(b)
	return 0
}

func runServe(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if wantsHelp(args) {
		//unchecked: CLI output; the process exit code, not a returned error, already reports the outcome
		fmt.Fprint(stdout, serveUsage)
		return 0
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	//unchecked: usage text on a help/error path; a failed write to stderr has nothing further to report
	fs.Usage = func() { fmt.Fprint(stderr, serveUsage) }
	endpoint := fs.String("endpoint", "", "")
	config := fs.String("config", getenv("INVENTORYD_CONFIG"), "")
	home := fs.String("home", "", "")
	ignoreEnvironmentRoots := fs.Bool("ignore-environment-roots", false, "")
	configRootsOnly := fs.Bool("config-roots-only", false, "")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *endpoint == "" {
		//unchecked: CLI output; the process exit code, not a returned error, already reports the outcome
		fmt.Fprint(stderr, "inventoryd serve: --endpoint is required\n\n"+serveUsage)
		return 2
	}
	address, err := serveEndpoint(*endpoint)
	if err != nil {
		//unchecked: stderr failure cannot change this pre-provider refusal
		fmt.Fprintf(stderr, "inventoryd serve: %v\n", err)
		return 2
	}
	env, err := serveEnvironment(*config, *home, getenv, *ignoreEnvironmentRoots || *configRootsOnly)
	if err != nil {
		//unchecked: CLI output; the process exit code, not a returned error, already reports the outcome
		fmt.Fprintf(stderr, "inventoryd serve: %v\n", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	adapters := serveAdapters(*configRootsOnly)
	// A store provider reads the store folder setting beside its
	// configuration file's extra_roots, which stays its fallback.
	var roots *storeRoots
	configEndpoint := getenv("ABSTRACTION_CONFIG_ENDPOINT")
	if configEndpoint != "" && *configRootsOnly {
		roots = &storeRoots{record: filepath.Join(filepath.Dir(env.DigestRecordPath()), "store-roots.json"),
			state: storeRootsState(env), stages: modelStages(layout.Current()), serves: servedStores(env.Config), written: writtenStores(env),
			//unchecked: a log line on stderr
			logf: func(err error) { fmt.Fprintf(stderr, "inventoryd serve: %v\n", err) }}
		adapters = []source.Adapter{configuredRoots{Adapter: adapters[0], roots: roots}}
	}
	take := func() snapshot.Result { return snapshot.Take(env, adapters) }
	pictureReload := false
	explicitConfig := false
	fs.Visit(func(f *flag.Flag) { explicitConfig = explicitConfig || f.Name == "config" })
	if *configRootsOnly && explicitConfig {
		if file := pictureReloadPath(*config, env.Config); file != "" {
			pictureReload = true
			take = pictureStoreTake(ctx, env, file, adapters[0], stderr)
		}
	}
	src := service.New(take)
	src.Hash = env.Digests.Request
	if roots != nil {
		config := configclient.NewWithTransport(listen.FrameClient{Endpoint: configEndpoint,
			Server: providerhost.RuntimeServer(getenv)})
		//unchecked: a log line on stderr; the watch keeps running
		logf := func(err error) { fmt.Fprintf(stderr, "inventoryd serve: %v\n", err) }
		if err := readStoreRoots(ctx, config, roots); err != nil {
			logf(err)
		}
		go watchStoreRoots(ctx, config, roots, logf)
	}
	if *configRootsOnly && !pictureReload {
		stopObservation := src.WatchFixedRoots(ctx, watchedRoots(env, roots), func(beforeListing func(string)) snapshot.Result {
			selected := env
			selected.BeforeListing = beforeListing
			return snapshot.Take(selected, adapters)
		})
		defer stopObservation()
	}
	host, err := service.Listen(address, src)
	if err != nil {
		//unchecked: CLI output; the process exit code, not a returned error, already reports the outcome
		fmt.Fprintf(stderr, "inventoryd serve: %v\n", err)
		return 1
	}
	host.OnError = func(err error) { fmt.Fprintf(stderr, "inventoryd serve: call: %v\n", err) }
	//unchecked: CLI output; the process exit code, not a returned error, already reports the outcome
	fmt.Fprintf(stdout, "inventoryd serving abstraction.storage/inventory-source@1 on %s\n", address)
	if err := host.Serve(ctx); err != nil {
		//unchecked: CLI output; the process exit code, not a returned error, already reports the outcome
		fmt.Fprintf(stderr, "inventoryd serve: %v\n", err)
		return 1
	}
	return 0
}

// pictureReloadPath selects only Setup's explicit, fixed catalogue after
// the ordinary startup loader accepted it.
func pictureReloadPath(config string, initial source.Config) string {
	if config == "" || len(initial.ExtraRoots) != 1 || initial.ExtraRoots[0].Store != source.SetupPictureStore {
		return ""
	}
	setup, err := layout.SetupConfig()
	if err != nil {
		return ""
	}
	path, err := filepath.Abs(config)
	if err != nil || !fileid.SamePathName(path, filepath.Join(setup, "picture-store", "inventoryd.json")) {
		return ""
	}
	return path
}

func userHome(getenv func(string) string) string {
	if runtime.GOOS == "windows" {
		if h := getenv("USERPROFILE"); h != "" {
			return h
		}
	} else if h := getenv("HOME"); h != "" {
		return h
	}
	//unchecked: a failure just leaves h empty, which the caller (environment) already checks and reports as "no home directory"
	h, _ := os.UserHomeDir()
	return h
}

// serveEndpoint routes CLI input only; bootstrap owns account placement.
func serveEndpoint(value string) (string, error) {
	windowsDrive := len(value) >= 3 && ((value[0] >= 'A' && value[0] <= 'Z') || (value[0] >= 'a' && value[0] <= 'z')) && value[1] == ':' && (value[2] == '/' || value[2] == '\\')
	if filepath.IsAbs(value) || strings.HasPrefix(value, "/") || strings.HasPrefix(value, `\\`) || windowsDrive || listen.MessageEndpoint(value) {
		return value, nil
	}
	address, err := bootstrap.Endpoint(value)
	if err != nil {
		return "", fmt.Errorf("resolve short endpoint (names use [a-z0-9-]+; use an explicit absolute endpoint path for other names): %w", err)
	}
	return address, nil
}

// watchedRoots is each folder the configuration file names and each folder
// a store root was accepted at, once each.
func watchedRoots(env source.Env, roots *storeRoots) []string {
	var out []string
	seen := map[string]bool{}
	add := func(dir string) {
		if dir != "" && !seen[filepath.Clean(dir)] {
			seen[filepath.Clean(dir)] = true
			out = append(out, dir)
		}
	}
	for _, root := range env.Config.ExtraRoots {
		if root.Path != "" {
			add(env.Expand(root.Path))
		}
	}
	if roots != nil {
		roots.mu.Lock()
		for _, root := range roots.roots {
			if root.Refusal == "" {
				add(root.Folder)
			}
		}
		roots.mu.Unlock()
	}
	return out
}

// storeRootsState is the folders a configured store root may neither be
// inside nor contain: inventoryd's own state, OA's provider and engine state
// under the account data folder, and OA's other state folders.
func storeRootsState(env source.Env) []string {
	state := []string{filepath.Dir(env.DigestRecordPath())}
	if dir, err := layout.DefaultProviderStateRoot(); err == nil {
		state = append(state, filepath.Dir(dir))
	}
	if dir, err := layout.SetupConfig(); err == nil {
		state = append(state, filepath.Dir(dir))
	}
	return append(state, oaStateFolders(layout.Current())...)
}

// modelStages is Setup's model stages folder on platform p, the one OA
// folder a store root may sit in: %LOCALAPPDATA%\oa\m on Windows and
// D/models on macOS and Linux.
func modelStages(p layout.Platform) string {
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

// oaStateFolders lists OA's account and machine state folders on platform
// p, from the layout package. A folder the platform cannot answer is skipped.
func oaStateFolders(p layout.Platform) []string {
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

// servedStores are the stores this inventoryd's configuration file names:
// the stores its registration lists.
func servedStores(config source.Config) map[string]bool {
	out := map[string]bool{}
	for _, root := range config.ExtraRoots {
		out[root.Store] = true
	}
	return out
}

// writtenStores is each store's folder as the configuration file names it.
func writtenStores(env source.Env) map[string]string {
	out := map[string]string{}
	for _, root := range env.Config.ExtraRoots {
		out[root.Store] = env.Expand(root.Path)
	}
	return out
}
