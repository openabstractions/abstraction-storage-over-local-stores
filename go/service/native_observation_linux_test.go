package service

import (
	"path/filepath"
	"testing"
)

func TestFixedRootRetiresParkedObserveAfterAncestorReplacement(t *testing.T) {
	parent, ancestor, root := makeTopologyFixture(t)
	s := parkedObservationRetires(t, root, func() {
		replaceFixtureTree(t, ancestor, filepath.Join(parent, "retired"), root)
	})
	assertFreshObject(t, s, "replacement.part")
}
