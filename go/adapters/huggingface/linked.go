package huggingface

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/openabstractions/abstraction-identity/fileid"
)

var (
	snapshotCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)
	snapshotBlob   = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
)

// OpenLinked opens the blob a snapshot link names (source.LinkedLayout):
// <repo>/snapshots/<commit>/<path> is a leaf link to
// ../../blobs/<digest> of the same repository. The link's parent and the blob
// are opened below root without following any other link; every other
// locator or link target is fileid.ErrLink.
func (Adapter) OpenLinked(root fileid.Handle, locator string, read fileid.Options) (fileid.Handle, error) {
	parts := strings.Split(locator, "/")
	if len(parts) < 4 || !strings.HasPrefix(parts[0], RepoPrefix) ||
		parts[1] != "snapshots" || !snapshotCommit.MatchString(parts[2]) {
		return fileid.Handle{}, fileid.ErrLink
	}
	parent, err := root.Beneath(path.Dir(locator), fileid.Options{})
	if err != nil {
		return fileid.Handle{}, err
	}
	defer parent.Close()
	dir, err := os.OpenRoot(parent.FileID().Path())
	if err != nil {
		return fileid.Handle{}, err
	}
	defer dir.Close()
	opened, err := dir.Open(".")
	if err != nil {
		return fileid.Handle{}, err
	}
	defer opened.Close()
	key, err := fileid.FileKeyOf(opened)
	if err != nil || key != parent.FileID().Key() {
		return fileid.Handle{}, fs.ErrPermission
	}
	target, err := dir.Readlink(parts[len(parts)-1])
	if err != nil {
		return fileid.Handle{}, err
	}
	digest, ok := strings.CutPrefix(filepath.ToSlash(target), strings.Repeat("../", len(parts)-2)+"blobs/")
	if !ok || !snapshotBlob.MatchString(digest) {
		return fileid.Handle{}, fileid.ErrLink
	}
	return root.Beneath(path.Join(parts[0], "blobs", digest), read)
}
