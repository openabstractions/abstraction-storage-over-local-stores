package source

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func safetensors(meta string) []byte {
	h := []byte(`{"__metadata__":` + meta + `}`)
	b := binary.LittleEndian.AppendUint64(nil, uint64(len(h)))
	return append(b, h...)
}

// A safetensors or ONNX file states its architecture through its own metadata
// or its folder's config.json; a file that states nothing has none.
func TestSafetensorsAndONNXStateTheirArchitecture(t *testing.T) {
	dir := t.TempDir()
	env := Env{Headers: NewHeaders()}

	own := filepath.Join(dir, "own", "Tiny-Chat.safetensors")
	writeIn(t, own, safetensors(`{"format":"pt","architecture":"Llama"}`))
	if got := env.Descriptor(own, "own/Tiny-Chat.safetensors", "tree"); got["architecture"] != "llama" || got["format"] != "safetensors" {
		t.Fatalf("own metadata: %v", got)
	}

	cfg := filepath.Join(dir, "Qwen-Chat", "model.safetensors")
	writeIn(t, cfg, safetensors(`{"format":"pt"}`))
	writeIn(t, filepath.Join(dir, "Qwen-Chat", "config.json"), []byte(`{"architectures":["Qwen2ForCausalLM"],"model_type":"qwen2"}`))
	if got := env.Descriptor(cfg, "Qwen-Chat/model.safetensors", "tree"); got["architecture"] != "qwen2" || got["family"] == "" {
		t.Fatalf("folder config: %v", got)
	}
	// A changed config is read again.
	writeIn(t, filepath.Join(dir, "Qwen-Chat", "config.json"), []byte(`{"model_type":"qwen3"}`))
	if got := env.Descriptor(cfg, "Qwen-Chat/model.safetensors", "tree"); got["architecture"] != "qwen3" {
		t.Fatalf("changed config: %v", got)
	}

	onnx := filepath.Join(dir, "Phi", "onnx", "model.onnx")
	writeIn(t, onnx, []byte("onnx bytes"))
	writeIn(t, filepath.Join(dir, "Phi", "config.json"), []byte(`{"model_type":"phi3"}`))
	if got := env.Descriptor(onnx, "Phi/onnx/model.onnx", "tree"); got["architecture"] != "phi3" || got["format"] != "onnx" {
		t.Fatalf("onnx: %v", got)
	}

	bare := filepath.Join(dir, "bare", "sd15.safetensors")
	writeIn(t, bare, []byte("not a safetensors file"))
	if got := env.Descriptor(bare, "bare/sd15.safetensors", "comfyui"); got["architecture"] != "" {
		t.Fatalf("a file stating nothing got an architecture: %v", got)
	}
	if got := (Env{}).Descriptor(cfg, "Qwen-Chat/model.safetensors", "tree"); got["architecture"] != "" {
		t.Fatalf("an environment with no cache read a file: %v", got)
	}
}

func writeIn(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, path, b)
}

// The leading bytes state GGUF and safetensors; other bytes state nothing.
func TestLeadingBytesStateTheFormat(t *testing.T) {
	dir := t.TempDir()
	for name, c := range map[string]struct {
		bytes  []byte
		format string
	}{
		"g": {header("llama", "Tiny", "135M", "", 18), "gguf"},
		"s": {safetensors(`{"format":"pt"}`), "safetensors"},
		"x": {[]byte("not a model file at all"), ""},
	} {
		p := filepath.Join(dir, name)
		write(t, p, c.bytes)
		if got := LeadingFormat(p); got != c.format {
			t.Fatalf("%s: %q, want %q", name, got, c.format)
		}
	}
	if got := LeadingFormat(filepath.Join(dir, "absent")); got != "" {
		t.Fatalf("an absent file: %q", got)
	}
}
