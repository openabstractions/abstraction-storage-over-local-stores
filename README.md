# abstraction-storage-over-local-stores

*For provider implementers. An application reads what this provider reports
through the runtime's `abstraction.storage/inventory@1`.*

This provider lists the model files that Ollama, LM Studio, the Hugging Face
cache and other programs already hold on one machine. It writes, moves or
deletes nothing in any store it reads.

**What's new here:** One read-only inventory of the model files Ollama, LM
Studio, the Hugging Face cache, ComfyUI and other applications already hold,
read in place.

## Start

The OpenAbstractions installer's "Local model stores" feature, on by default,
ships `inventoryd` and declares it to the runtime, which starts it on demand.
Go code imports the module with
`go get github.com/openabstractions/abstraction-storage-over-local-stores/go@v0.8.0`.
To build `inventoryd` from this repository:

```sh
cd go
go build -o bin/ ./cmd/inventoryd
bin/inventoryd snapshot --json
bin/inventoryd serve --endpoint inventoryd-v1
```

[How the runtime accepts a source](#how-the-runtime-accepts-a-source) shows the
`openabstractions provider add` line that declares it to the runtime.

## What it reads

The full list is Ollama,
Hugging Face's hub cache, Lemonade, LM Studio, ComfyUI, FastFlowLM, Jan, Stability
Matrix, Pinokio, SwarmUI, operator-named directories and ASUS's AI model
folders (MuseTree's among them). For each it reports what the store holds and
which program's own index says depends on it. It reads
directory listings, sizes, modification times, each program's own index files
and the key-value header of each GGUF weight file, which is where a model
descriptor's architecture, size label, fine-tune and base come from. In an
operator-named root it reads each zip by its central directory and reports
each member as an object of its own. Its snapshots read no
tensor and hash nothing ([CONTRACT.md](CONTRACT.md)) except in ASUS's
model folders. There a file whose path and size match a pinned public release,
and that SYSTEM, Administrators or TrustedInstaller owns with no other
account able to change it, is hashed once per size, modification time and
file identity, in the background, and listed only when its SHA-256 is the
release's (LS-12); the `inventoryd containers --hash` diagnostic hashes
container members within an allowance its caller names (LS-10). Zip members
are LS-8 and LS-9, the no-tensor rule is LS-6, and the read-only rule is LS-7.

This layer is `abstraction-storage`'s [`abstraction.storage/inventory-source@1`](https://github.com/openabstractions/abstraction-storage/blob/main/content.thrift)
provider. It never talks to applications: the runtime composes every accepted
source into `Inventory`, which applications read under
`abstraction.storage/inventory.read`.

## Layout

- **`go/adapters/`** — one package per store: `ollama`, `huggingface`,
  `lemonade` (the Hugging Face cache Lemonade shares, where its
  `.lemonade_registry.json` and `user_models.json` selections become holds,
  a `models_dir` of its own, its `extra_models_dir`, and ModelScope
  repositories it downloads into the cache as `modelscope--models--<org>--<repo>`),
  `lmstudio`, `comfyui`, `fastflowlm`, `jan`, `stabilitymatrix`, `pinokio`,
  `swarmui`, `extra` (operator-named directories from configuration and
  `ABSTRACTION_MODEL_ROOTS`), `asusai` (`%ProgramData%\ASUS\AICreator`,
  `LLMServer\models` and `WhisperRecorder\models`, read against a pin table of
  public releases, LS-12; Windows only, where the folders exist and names
  match ignoring case, so its matching tests skip elsewhere), and `tree`, the shared reader for stores whose
  directory tree is their only index (LM Studio, ComfyUI, Stability Matrix,
  Pinokio's drive, SwarmUI, Lemonade's extra models directory and operator
  roots). Each adapter's package doc names exactly what it reads.
  `go/adapters/tree/tree.go` and `go/adapters/jan/jan.go` apply
  `source.IsWeightFile` ([CONTRACT.md](CONTRACT.md) LS-1, LS-2); the Hugging
  Face adapter's `matchBlobBySize` implements LS-3 through LS-5.
- **`go/service/`** — `source.go`'s `Source` implements `InventorySource`
  over one machine, journaling changes between observations and paging
  snapshots; `host.go`'s `Host` serves it on the shared identity-bound native
  transport (a named pipe on Windows, an account-scoped socket elsewhere),
  admitting only callers of this account.
- **`go/source/`** — what every adapter shares: `Env` and `Config` (the
  operator configuration shape, `env.go`), the stat-only `Walk` (`walk.go`),
  the `Manifest`/`Hold`/`Dangling` constructors with the seeded roles,
  purposes and kinds (`manifest.go`), and the `abstraction.model/descriptor@1`
  fields an adapter fills from a store's own naming and a file's own header,
  cached by size and modification time (`descriptor.go`), and `Digests`, the
  record of LS-12's whole-file digests, hashed in the background and kept
  in a folder private to this account in OA's own cache
  (`digests.go`).
- **`go/container/`** — zip containers read without extraction: `Members`
  reads central directories (LS-8, LS-9, LS-11), `HashMembers` hashes weight
  members in place or by streaming decompression within an `Allowance`
  (LS-10), `Copies` finds loose files holding the same bytes, and `MemberLocator`
  spells a member's locator.
- **`go/gguf/`** — the GGUF key-value header reader: architecture,
  quantisation, base name, size label, fine-tune and base model, read without
  opening a tensor.
- **`go/cmd/inventoryd/`** — the command described below.
- **`go/snapshot/`** — `Take` runs every adapter over one `Env` and composes
  their observations into one `Result`: the contract records
  (`content.SourceDescription`, `content.SourcePage`) plus per-store
  `Summary` totals, in report order `ollama, huggingface, lemonade, lmstudio,
  comfyui, fastflowlm, jan, stabilitymatrix, pinokio, swarmui, extra, asusai`
  ([`go/snapshot/snapshot.go`](go/snapshot/snapshot.go)).
- **`go/internal/`** — `fixture`, a synthetic machine used only by this
  module's own tests.

`inventoryd` is the one binary this layer produces; `snapshot` is its
diagnostic subcommand.

## inventoryd: the provider

`inventoryd` ([`go/cmd/inventoryd/main.go`](go/cmd/inventoryd/main.go))
serves `abstraction.storage/inventory-source@1` to the runtime.

```
inventoryd serve --endpoint NAME [--config FILE] [--home DIR]
inventoryd snapshot --json [--config FILE] [--home DIR]
inventoryd help
```

`--endpoint` short names use `[a-z0-9-]+` and resolve through the current
account's bootstrap namespace. Absolute endpoint paths and full Windows named
pipes are passed verbatim.

`serve` answers `Describe`, `Snapshot`, `Observe` and `Verify` on the named
local endpoint until interrupted; `Remove` always returns `unsupported`
because this provider lists no remove capability
([`go/service/source.go`](go/service/source.go)). Every call is
rechecked against the connecting peer: a caller of another account reads
`forbidden`, an identity the transport could not establish is the error code
`caller_unavailable`, and a caller below the platform's [Program](https://openabstractions.github.io/reference.html#concept-identity.listener-program-need) proof is
`identity_required` ([`go/service/host.go`](go/service/host.go)).
`--config FILE` (or `$INVENTORYD_CONFIG`) names an optional JSON file for
stores with no fixed location — `comfyui`, `swarmui`, `stability_matrix`,
`pinokio`, `fastflowlm` and `extra_roots`; `ABSTRACTION_MODEL_ROOTS` adds
extra roots the same way `abstraction-model`'s own inventory already honours
them. Running `inventoryd help` (or with no arguments) prints the current
option list and the configuration shape in full.

`go test ./...` from `go/` covers every adapter, `service`, `snapshot`,
`source` and the `inventoryd` command.

### How the runtime accepts a source

The runtime reads a source over the shared identity-bound transport, and
accepts it only under an `abstraction.storage/inventory.provide` rule naming
the bound program and its stores. A declaration in its provider registry,
`abstraction.facade/registry@1` (facade FAC-R2 and FAC-R3), names the source:

```
openabstractions provider add local-stores --program /abs/path/inventoryd \
  --provider-endpoint inventoryd-v1 --contract abstraction.storage/inventory-source@1 \
  --arg serve --arg --endpoint --arg {endpoint} --store ollama --store huggingface
```

The declaration is `providers/local-stores.json` in the runtime state, with
the resources `store:ollama` and `store:huggingface`. The command writes `inventory.provide` on `store:ollama` and `store:huggingface`
for that program, with why `provider add`. The runtime launches `inventoryd`
when it starts serving, restarts it after an exit, and calls endpoint@1
`Describe` and then the source's own `Describe` over a connection that
requires the declared program as the server. It accepts each described store
that the declaration names and the rule permits, and lists them as `accepted`
in `openabstractions provider list`. A source
nobody declared is never read, a process at the endpoint running another
program is `refused`, and a store the person denies is dropped at the next
reading.

The runtime serves `abstraction.storage/inventory@1` on its storage endpoint,
composed from every accepted source: stores on the first page, then
manifests, stray objects and dangling references, gated by
`abstraction.storage/inventory.read` and filtered per digest by the content
read policy (`abstraction-storage/CONTRACT.md`, "Composed inventory"). The
router's model catalogue carries the store names as `held_in` for each family
and alias. Nothing registers `inventoryd` as a persistent platform service.

## snapshot: a diagnostic

`go/snapshot` is a diagnostic. `inventoryd snapshot --json` prints, once, to
stdout, what `Describe` and a complete `Snapshot` would report: the source
description, the full `SourcePage` (every store, every manifest with its
observed holds, every stray object no manifest names, every dangling
reference), an `observed_at` timestamp, elapsed seconds, and per-store
`Summary` totals — object and byte counts, partial and unheld bytes, held
bytes by holder program, and error counts
([`go/snapshot/snapshot.go`](go/snapshot/snapshot.go)). An operator or a test
reads with it what the provider sees without standing up a listener.

## Requirements

**Go** 1.26 or later ([`go/go.mod`](go/go.mod)), plus
[`abstraction-identity`](https://github.com/openabstractions/abstraction-identity),
[`abstraction-storage/go`](https://github.com/openabstractions/abstraction-storage)
(the content records this layer composes into),
`abstraction-identity`'s `go/privatedir` (identity ID-D1, which keeps
LS-12's digest record private to this account) and `go/trustedpath`
(ID-D2, LS-12's owner and access check), `golang.org/x/sys` (file identity, delete-sharing reads and the
owner check on Windows). The ComfyUI and Jan index files are read by the
in-house `internal/indexyaml`.

## Licence

Apache-2.0. See [LICENSE](LICENSE), published beside this file at the
repository root.
