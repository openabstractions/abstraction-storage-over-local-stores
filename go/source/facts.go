package source

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	fileidentity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/gguf"
)

// safetensorsHeaderBudget bounds the JSON header a safetensors file's facts
// are read from. A larger header leaves the file's own metadata unread and
// the folder's config answers.
const safetensorsHeaderBudget = 8 << 20

// configBudget bounds a model folder's config.json.
const configBudget = 1 << 20

// FileFacts is what a weights file states about itself, in the fields a GGUF
// header fills: a GGUF file's header, and for safetensors or ONNX the
// architecture its own metadata names or, when it names none, the model
// folder's config.json beside it (model_type), with the folder's name as the
// model's name. It answers false when the file
// states nothing. Each read is bounded and cached per file version, the
// config's version included.
func (e Env) FileFacts(path, format string) (gguf.General, bool) {
	switch format {
	case "gguf":
		return e.Header(path)
	case "safetensors", "onnx":
	default:
		return gguf.General{}, false
	}
	if e.Headers == nil {
		return gguf.General{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return gguf.General{}, false
	}
	defer f.Close()
	stamp, st, err := fileidentity.FileStamp(f)
	if err != nil || !st.Mode().IsRegular() {
		return gguf.General{}, false
	}
	config := folderConfig(path)
	if config != "" {
		if cs, ok := fileStampAt(config); ok {
			stamp += "|" + cs
		}
	}
	key := "facts:" + path
	e.Headers.mu.Lock()
	defer e.Headers.mu.Unlock()
	if e.Headers.at == nil {
		e.Headers.at = map[string]headerEntry{}
	}
	if c, seen := e.Headers.at[key]; seen && c.stamp == stamp {
		return c.g, c.ok
	}
	g := gguf.General{}
	if format == "safetensors" {
		g.Architecture = safetensorsArchitecture(f)
	}
	if g.Architecture == "" && config != "" {
		// The folder a config describes is named for its model.
		g.Architecture, g.Name = configArchitecture(config), filepath.Base(filepath.Dir(config))
	}
	arch := g.Architecture
	e.Headers.at[key] = headerEntry{stamp: stamp, g: g, ok: arch != ""}
	return g, arch != ""
}

// folderConfig is the config.json that describes the model whose weights are
// at path: beside the file, or for an export folder named "onnx" one level up.
// It answers "" when there is none.
func folderConfig(path string) string {
	dir := filepath.Dir(path)
	if c := filepath.Join(dir, "config.json"); IsFile(c) {
		return c
	}
	if strings.EqualFold(filepath.Base(dir), "onnx") {
		if c := filepath.Join(filepath.Dir(dir), "config.json"); IsFile(c) {
			return c
		}
	}
	return ""
}

func fileStampAt(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	stamp, st, err := fileidentity.FileStamp(f)
	if err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	return stamp, true
}

// safetensorsArchitecture reads the architecture a safetensors file's
// __metadata__ names, "" when its header is unreadable, over budget or
// names none.
func safetensorsArchitecture(r io.Reader) string {
	var n uint64
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil || n == 0 || n > safetensorsHeaderBudget {
		return ""
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return ""
	}
	var h struct {
		Metadata map[string]string `json:"__metadata__"`
	}
	if json.Unmarshal(b, &h) != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(h.Metadata["architecture"]))
}

// configArchitecture reads model_type from a model folder's config.json, ""
// when the file is unreadable, over budget or names none.
func configArchitecture(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, configBudget+1))
	if err != nil || len(b) > configBudget {
		return ""
	}
	var c struct {
		ModelType string `json:"model_type"`
	}
	if json.Unmarshal(b, &c) != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(c.ModelType))
}

// LeadingFormat is the model format the leading bytes of the file at path
// state: "gguf" for GGUF's magic, "safetensors" for a safetensors header
// (an eight-byte little-endian length within budget, then a JSON object),
// "" for anything else or an unreadable file. It reads nine bytes.
func LeadingFormat(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var b [9]byte
	n, _ := io.ReadFull(f, b[:])
	switch {
	case n >= 4 && string(b[:4]) == gguf.Magic:
		return "gguf"
	case n == 9 && b[8] == '{':
		if size := binary.LittleEndian.Uint64(b[:8]); size >= 2 && size <= safetensorsHeaderBudget {
			return "safetensors"
		}
	}
	return ""
}
