package service

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestFixedRootRetiresParkedObserveAfterAncestorAttributeChange(t *testing.T) {
	_, ancestor, root := makeTopologyFixture(t)
	rootBefore, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(ancestor)
	if err != nil {
		t.Fatal(err)
	}
	before, err := windows.GetFileAttributes(name)
	if err != nil || before&windows.FILE_ATTRIBUTE_HIDDEN != 0 {
		t.Fatalf("ancestor fixture must start visible: attributes %x, error %v", before, err)
	}
	s := parkedObservationRetires(t, root, func() {
		if err := windows.SetFileAttributes(name, windows.FILE_ATTRIBUTE_HIDDEN); err != nil {
			t.Fatal(err)
		}
		after, err := windows.GetFileAttributes(name)
		if err != nil || after&windows.FILE_ATTRIBUTE_HIDDEN == 0 {
			t.Fatalf("ancestor fixture stayed visible: attributes %x, error %v", after, err)
		}
	})
	rootAfter, err := os.Stat(root)
	if err != nil || !os.SameFile(rootBefore, rootAfter) {
		t.Fatalf("observed root identity changed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "fresh.part"), []byte("fresh"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertFreshObject(t, s, "fresh.part")
}

func TestFixedRootRetiresParkedObserveAfterRootReplacement(t *testing.T) {
	_, _, root := makeTopologyFixture(t)
	// The observed directory has no open descendant. On NTFS, renaming
	// an enclosing tree with open descendants fails before any event.
	s := parkedObservationRetires(t, root, func() {
		replaceFixtureTree(t, root, filepath.Join(filepath.Dir(root), "retired"), root)
	})
	assertFreshObject(t, s, "replacement.part")
}
