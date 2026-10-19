package gguf_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/openabstractions/abstraction-storage-over-local-stores/go/gguf"
)

// table describes a synthetic GGUF file with a tensor table: its key-value
// pairs (written raw), its tensor infos and the data bytes after them.
type table struct {
	version   uint32
	count     *uint64 // the tensor count written, when it differs from len(infos)
	alignment *uint32
	kv        [][]byte
	infos     []info
	data      int
}

type info struct {
	name   string
	dims   []uint64
	kind   uint32
	offset uint64
}

func str(b []byte, s string) []byte {
	b = binary.LittleEndian.AppendUint64(b, uint64(len(s)))
	return append(b, s...)
}

func (t table) bytes() []byte {
	version := t.version
	if version == 0 {
		version = 3
	}
	b := append([]byte(nil), "GGUF"...)
	b = binary.LittleEndian.AppendUint32(b, version)
	count := uint64(len(t.infos))
	if t.count != nil {
		count = *t.count
	}
	b = binary.LittleEndian.AppendUint64(b, count)
	pairs := len(t.kv)
	if t.alignment != nil {
		pairs++
	}
	b = binary.LittleEndian.AppendUint64(b, uint64(pairs))
	for _, kv := range t.kv {
		b = append(b, kv...)
	}
	if t.alignment != nil {
		b = str(b, "general.alignment")
		b = binary.LittleEndian.AppendUint32(b, 4)
		b = binary.LittleEndian.AppendUint32(b, *t.alignment)
	}
	for _, in := range t.infos {
		b = str(b, in.name)
		b = binary.LittleEndian.AppendUint32(b, uint32(len(in.dims)))
		for _, d := range in.dims {
			b = binary.LittleEndian.AppendUint64(b, d)
		}
		b = binary.LittleEndian.AppendUint32(b, in.kind)
		b = binary.LittleEndian.AppendUint64(b, in.offset)
	}
	align := 32
	if t.alignment != nil && *t.alignment != 0 {
		align = int(*t.alignment)
	}
	for len(b)%align != 0 {
		b = append(b, 0)
	}
	return append(b, make([]byte, t.data)...)
}

func stringKV(key, value string) []byte {
	b := str(nil, key)
	b = binary.LittleEndian.AppendUint32(b, 8)
	return str(b, value)
}

func stringsKV(key string, n int) []byte {
	b := str(nil, key)
	b = binary.LittleEndian.AppendUint32(b, 9)
	b = binary.LittleEndian.AppendUint32(b, 8)
	b = binary.LittleEndian.AppendUint64(b, uint64(n))
	for i := 0; i < n; i++ {
		b = str(b, "token")
	}
	return b
}

func read(t *testing.T, b []byte) ([]gguf.Tensor, error) {
	t.Helper()
	return gguf.ReadTensors(bytes.NewReader(b), int64(len(b)))
}

func u32p(v uint32) *uint32 { return &v }
func u64p(v uint64) *uint64 { return &v }

// The table names every tensor in file order with the absolute offset of its
// data: the data starts at the alignment after the table, past metadata and
// arrays the reader walks without keeping.
func TestReadTensorsGivesAbsoluteOffsetsInFileOrder(t *testing.T) {
	tb := table{
		kv: [][]byte{stringKV("general.architecture", "llama"), stringsKV("tokenizer.ggml.tokens", 1000)},
		infos: []info{
			{"token_embd.weight", []uint64{64, 100}, 1, 0},
			{"blk.0.attn_norm.weight", []uint64{64}, 0, 12800},
			{"output.weight", []uint64{64, 100}, 8, 13056},
		},
		data: 13056 + 3400,
	}
	b := tb.bytes()
	got, err := read(t, b)
	if err != nil {
		t.Fatal(err)
	}
	start := int64(len(b) - tb.data)
	if start%32 != 0 {
		t.Fatalf("fixture data start %d", start)
	}
	want := []int64{start, start + 12800, start + 13056}
	if len(got) != 3 {
		t.Fatalf("%d tensors", len(got))
	}
	for i, ten := range got {
		if ten.Offset != want[i] || ten.Name != tb.infos[i].name || ten.Type != tb.infos[i].kind || len(ten.Dims) != len(tb.infos[i].dims) {
			t.Fatalf("tensor %d: %+v, want offset %d", i, ten, want[i])
		}
	}
}

// general.alignment moves the data start and every offset with it.
func TestReadTensorsFollowsTheFilesAlignment(t *testing.T) {
	tb := table{alignment: u32p(4096), infos: []info{{"a", []uint64{8}, 0, 0}, {"b", []uint64{8}, 0, 4096}}, data: 8192}
	b := tb.bytes()
	got, err := read(t, b)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Offset != 4096 || got[1].Offset != 8192 {
		t.Fatalf("offsets %d, %d; want 4096, 8192", got[0].Offset, got[1].Offset)
	}
}

// Each malformed table is refused as ErrTensorTable (or not GGUF at all),
// never read as a shorter or wrapped table.
func TestReadTensorsRefusesMalformedTables(t *testing.T) {
	one := []info{{"a", []uint64{4, 4}, 0, 0}}
	cases := map[string]table{
		"dimension product wraps": {infos: []info{{"a", []uint64{1 << 32, 1 << 32}, 0, 0}}, data: 64},
		"five dimensions":         {infos: []info{{"a", []uint64{1, 1, 1, 1, 1}, 0, 0}}, data: 64},
		"name of 64 bytes":        {infos: []info{{strings.Repeat("n", 64), []uint64{4}, 0, 0}}, data: 64},
		"offset past the file":    {infos: []info{{"a", []uint64{4}, 0, 1 << 20}}, data: 64},
		"offset off alignment":    {infos: []info{{"a", []uint64{4}, 0, 0}, {"b", []uint64{4}, 0, 33}}, data: 128},
		"out of file order":       {infos: []info{{"a", []uint64{4}, 0, 64}, {"b", []uint64{4}, 0, 0}}, data: 128},
		"same offset twice":       {infos: []info{{"a", []uint64{4}, 0, 0}, {"b", []uint64{4}, 0, 0}}, data: 128},
		"repeated name":           {infos: []info{{"a", []uint64{4}, 0, 0}, {"a", []uint64{4}, 0, 32}}, data: 128},
		"count past the file":     {count: u64p(1000), infos: one, data: 64},
		"count past the bound":    {count: u64p(1<<20 + 1), infos: one, data: 64},
		"zero alignment":          {alignment: u32p(0), infos: one, data: 64},
		"alignment no power of 2": {alignment: u32p(48), infos: one, data: 64},
		"starts at the file end":  {infos: []info{{"a", []uint64{4}, 0, 0}}, data: 0},
		"offset wraps int64":      {infos: []info{{"a", []uint64{4}, 0, math.MaxUint64 - 31}}, data: 64},
	}
	for name, tb := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := read(t, tb.bytes()); !errors.Is(err, gguf.ErrTensorTable) {
				t.Fatalf("read as %v, want ErrTensorTable", err)
			}
		})
	}
	// A truncated file, at every length inside the table.
	b := table{kv: [][]byte{stringKV("general.name", "x")}, infos: one, data: 64}.bytes()
	for n := 4; n < len(b)-64-32; n++ {
		if _, err := read(t, b[:n]); err == nil {
			t.Fatalf("a file cut at %d bytes was read", n)
		}
	}
	if _, err := read(t, []byte("GGML\x03\x00\x00\x00")); !errors.Is(err, gguf.ErrNotGGUF) {
		t.Fatalf("wrong magic read as %v", err)
	}
	if _, err := read(t, table{version: 1, infos: one, data: 64}.bytes()); err == nil {
		t.Fatal("version 1 was read")
	}
}

// A tensor with no elements may share its offset with the next one.
func TestReadTensorsAcceptsAnEmptyTensorBeforeItsSuccessor(t *testing.T) {
	tb := table{infos: []info{{"e", []uint64{0, 4}, 0, 0}, {"a", []uint64{4}, 0, 0}}, data: 64}
	got, err := read(t, tb.bytes())
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Offset != got[1].Offset {
		t.Fatalf("offsets %d, %d", got[0].Offset, got[1].Offset)
	}
}
