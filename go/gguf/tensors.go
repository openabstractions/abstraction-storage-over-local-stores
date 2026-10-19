package gguf

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
)

// Tensor is one entry of a GGUF file's tensor table: its name, its shape as
// ggml numbers it (dimension 0 first), its ggml type number and the absolute
// file offset where its data starts. The table states no data length; a
// tensor's data ends where the next tensor's begins, and the last ends at the
// end of the file (provider kit KIT-MR9).
type Tensor struct {
	Name   string
	Dims   []uint64
	Type   uint32
	Offset int64
}

// Bounds of a tensor table, as ggml's own reader states them: at most four
// dimensions and names shorter than 64 bytes (GGML_MAX_DIMS, GGML_MAX_NAME).
// maxTensors and maxPairs bound the counts a header may claim; the reader
// also refuses a count whose entries cannot fit in the file.
const (
	maxDims          = 4
	maxTensorName    = 63
	maxTensors       = 1 << 20
	maxPairs         = 1 << 20
	defaultAlignment = 32
)

// ErrTensorTable says a GGUF file's tensor table breaks a bound: a count,
// a name or a shape past ggml's limits, a dimension product that overflows,
// an offset off the alignment, past the file or out of file order.
var ErrTensorTable = errors.New("gguf: the tensor table is malformed")

// ReadTensors reads the tensor table of the GGUF file r, size bytes long:
// every tensor in the order the file lists it, which is the order of their
// data, with absolute data offsets. It walks the key-value section to its
// end (for general.alignment) without holding array values, and reads no
// tensor data. Every read is bounded by size.
func ReadTensors(r io.ReaderAt, size int64) ([]Tensor, error) {
	if size < 0 {
		return nil, fmt.Errorf("%w: negative file size", ErrTensorTable)
	}
	d := &decoder{r: bufio.NewReaderSize(io.NewSectionReader(r, 0, size), 64<<10), left: size}
	var magic [4]byte
	if err := d.full(magic[:]); err != nil || string(magic[:]) != Magic {
		return nil, ErrNotGGUF
	}
	version, err := d.u32()
	if err != nil {
		return nil, tableErr(err)
	}
	if version < 2 || version > 3 {
		return nil, fmt.Errorf("gguf version %d is not readable here", version)
	}
	count, err := d.u64()
	if err != nil {
		return nil, tableErr(err)
	}
	pairs, err := d.u64()
	if err != nil {
		return nil, tableErr(err)
	}
	if count > maxTensors || pairs > maxPairs {
		return nil, fmt.Errorf("%w: %d tensors and %d key-value pairs", ErrTensorTable, count, pairs)
	}
	alignment := uint64(defaultAlignment)
	aligned := false
	for i := uint64(0); i < pairs; i++ {
		key, err := d.str()
		if err != nil {
			return nil, tableErr(err)
		}
		kind, err := d.u32()
		if err != nil {
			return nil, tableErr(err)
		}
		if key == "general.alignment" {
			if aligned || kind != tUint32 {
				return nil, fmt.Errorf("%w: general.alignment is repeated or no uint32", ErrTensorTable)
			}
			v, err := d.u32()
			if err != nil {
				return nil, tableErr(err)
			}
			if v == 0 || v&(v-1) != 0 {
				return nil, fmt.Errorf("%w: alignment %d is no power of two", ErrTensorTable, v)
			}
			alignment, aligned = uint64(v), true
			continue
		}
		if err := d.skipValue(kind); err != nil {
			return nil, tableErr(err)
		}
	}
	tensors := make([]Tensor, 0, min(count, 4096))
	names := make(map[string]bool, min(count, 4096))
	relative := make([]uint64, 0, min(count, 4096))
	for i := uint64(0); i < count; i++ {
		n, err := d.u64()
		if err != nil {
			return nil, tableErr(err)
		}
		if n > maxTensorName {
			return nil, fmt.Errorf("%w: tensor %d's name is %d bytes", ErrTensorTable, i, n)
		}
		name := make([]byte, n)
		if err := d.full(name); err != nil {
			return nil, tableErr(err)
		}
		if names[string(name)] {
			return nil, fmt.Errorf("%w: tensor %q is listed twice", ErrTensorTable, name)
		}
		names[string(name)] = true
		dims, err := d.u32()
		if err != nil {
			return nil, tableErr(err)
		}
		if dims > maxDims {
			return nil, fmt.Errorf("%w: tensor %q has %d dimensions", ErrTensorTable, name, dims)
		}
		t := Tensor{Name: string(name), Dims: make([]uint64, dims)}
		elements := uint64(1)
		for j := range t.Dims {
			if t.Dims[j], err = d.u64(); err != nil {
				return nil, tableErr(err)
			}
			if t.Dims[j] != 0 && elements > math.MaxInt64/t.Dims[j] {
				return nil, fmt.Errorf("%w: tensor %q's dimension product overflows", ErrTensorTable, name)
			}
			elements *= t.Dims[j]
		}
		if t.Type, err = d.u32(); err != nil {
			return nil, tableErr(err)
		}
		off, err := d.u64()
		if err != nil {
			return nil, tableErr(err)
		}
		if off%alignment != 0 {
			return nil, fmt.Errorf("%w: tensor %q's offset %d is off the %d-byte alignment", ErrTensorTable, name, off, alignment)
		}
		if k := len(relative); k > 0 {
			prev := relative[k-1]
			if off < prev || (off == prev && !empty(tensors[k-1])) {
				return nil, fmt.Errorf("%w: tensor %q is out of file order", ErrTensorTable, name)
			}
		}
		relative = append(relative, off)
		tensors = append(tensors, t)
	}
	// The data starts at the next multiple of the alignment after the table.
	end := uint64(size - d.left)
	start := (end + alignment - 1) / alignment * alignment
	if start < end || start > uint64(size) {
		if count == 0 {
			return tensors, nil
		}
		return nil, fmt.Errorf("%w: the tensor data starts past the end of the file", ErrTensorTable)
	}
	for i := range tensors {
		if relative[i] > uint64(size)-start {
			return nil, fmt.Errorf("%w: tensor %q starts past the end of the file", ErrTensorTable, tensors[i].Name)
		}
		at := start + relative[i]
		if at == uint64(size) && !empty(tensors[i]) {
			return nil, fmt.Errorf("%w: tensor %q starts at the end of the file", ErrTensorTable, tensors[i].Name)
		}
		tensors[i].Offset = int64(at)
	}
	return tensors, nil
}

// empty says a tensor has no elements, and so no data bytes.
func empty(t Tensor) bool {
	for _, n := range t.Dims {
		if n == 0 {
			return true
		}
	}
	return false
}

// skipValue reads past one value of kind.
func (d *decoder) skipValue(kind uint32) error {
	switch kind {
	case tString:
		n, err := d.u64()
		if err != nil {
			return err
		}
		return d.skip(int64(n))
	case tArray:
		return d.skipArray()
	}
	width, ok := fixedWidth[kind]
	if !ok {
		return fmt.Errorf("%w: value type %d", ErrTensorTable, kind)
	}
	return d.skip(width)
}

// tableErr names a read that ran past the end of the file, or an array
// nesting or length the decoder refused, as a malformed table.
func tableErr(err error) error {
	if errors.Is(err, ErrTensorTable) {
		return err
	}
	if errors.Is(err, errBudget) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: it runs past the end of the file", ErrTensorTable)
	}
	return fmt.Errorf("%w: %v", ErrTensorTable, err)
}
