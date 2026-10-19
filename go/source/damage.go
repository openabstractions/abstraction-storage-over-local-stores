package source

import (
	"context"
	"sync"

	api "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"
	"github.com/openabstractions/abstraction-storage/go/modelfiles"
)

// DamageReports is modelfiles.DamageReports for a provider that reads
// the stores inventoryd reads. Against a runtime of an earlier version it
// drops the file's entry in the digest record at env's record path, as
// that runtime expects, and the next listing hashes the file again.
func DamageReports(ctx context.Context, env Env, inventory func() (*api.InventoryClient, error), logf func(string, ...any)) func(path, digest string) {
	var once sync.Once
	var digests *Digests
	earlier := func(path string) {
		once.Do(func() { digests = NewDigestReader(env.DigestRecordPath()) })
		digests.Forget(path)
	}
	return modelfiles.DamageReports(ctx, inventory, earlier, logf)
}
