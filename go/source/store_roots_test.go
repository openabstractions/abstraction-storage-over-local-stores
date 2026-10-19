package source

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckStoreRootsRecordsAndRefuses(t *testing.T) {
	base := t.TempDir()
	picture, state := filepath.Join(base, "pictures"), filepath.Join(base, "oa-state")
	for _, d := range []string{picture, state, filepath.Join(state, "inner")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "link")
	linked := os.Symlink(picture, link) == nil
	roots := map[string]string{"oa-picture": picture, "relative": "pictures", "inside": filepath.Join(state, "inner"),
		"missing": filepath.Join(base, "missing")}
	if linked {
		roots["linked"] = link
	}
	recorded := map[string]string{}
	got := map[string]StoreRoot{}
	for _, r := range CheckStoreRoots(t.Context(), roots, []string{state}, "", recorded) {
		got[r.Store] = r
	}
	want := map[string]StoreRootRefusal{"oa-picture": "", "relative": RootNotLocal, "inside": RootInsideState, "missing": RootNotFolder}
	if linked {
		want["linked"] = RootLink
	}
	for store, refusal := range want {
		if got[store].Refusal != refusal {
			t.Errorf("%s: refusal %q, want %q", store, got[store].Refusal, refusal)
		}
	}
	if got["oa-picture"].FileKey == "" || recorded[RecordedRootKey("oa-picture", picture)] != got["oa-picture"].FileKey {
		t.Fatalf("the accepted folder's key was not recorded: %+v %v", got["oa-picture"], recorded)
	}
	if err := os.Rename(picture, picture+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(picture, 0o755); err != nil {
		t.Fatal(err)
	}
	again := CheckStoreRoots(t.Context(), map[string]string{"oa-picture": picture}, []string{state}, "", recorded)
	if again[0].Refusal != RootReplaced {
		t.Fatalf("a replaced folder: %+v", again[0])
	}
}
