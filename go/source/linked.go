package source

import "github.com/openabstractions/abstraction-identity/fileid"

// LinkedLayout is a store adapter whose layout places links below a store's
// root, such as the Hugging Face cache's snapshot links into blobs.
// OpenLinked opens, below root, the file a link at locator names under that
// layout's own rules. A link the layout does not define is fileid.ErrLink.
// A reader that meets a link in a store asks the store's adapter through
// this interface and names no program itself.
type LinkedLayout interface {
	OpenLinked(root fileid.Handle, locator string, read fileid.Options) (fileid.Handle, error)
}

// LinkedLayoutOf is the LinkedLayout of the adapter among adapters whose
// program is program, if that adapter has one.
func LinkedLayoutOf(adapters []Adapter, program string) (LinkedLayout, bool) {
	for _, a := range adapters {
		if a.Program() != program {
			continue
		}
		layout, ok := a.(LinkedLayout)
		return layout, ok
	}
	return nil, false
}
