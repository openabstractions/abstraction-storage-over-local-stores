package main

import (
	"context"
	"fmt"
	"io"

	content "github.com/openabstractions/abstraction-storage/go/abstraction/storage/content"

	"github.com/openabstractions/abstraction-storage-over-local-stores/go/snapshot"
	"github.com/openabstractions/abstraction-storage-over-local-stores/go/source"
)

// pictureStoreTake keeps the one configuration used by each observation.
// service.Source serializes new observations and shares the one in flight.
func pictureStoreTake(ctx context.Context, env source.Env, file string, adapter source.Adapter, log io.Writer) func() snapshot.Result {
	original := env.Config
	lastGood := original
	unreadable := false
	return func() snapshot.Result {
		config, err := source.ReadSetupPictureConfig(ctx, file, original)
		failed := err != nil
		if !failed {
			lastGood = config
		}
		if failed != unreadable {
			if failed {
				fmt.Fprintln(log, "inventoryd: picture store configuration could not be read, using the last good catalogue")
			} else {
				fmt.Fprintln(log, "inventoryd: picture store configuration is readable again")
			}
			unreadable = failed
		}
		selected := env
		selected.Config = lastGood
		return snapshot.Take(selected, []source.Adapter{pictureStoreObservation{Adapter: adapter, unreadable: failed}})
	}
}

type pictureStoreObservation struct {
	source.Adapter
	unreadable bool
}

func (o pictureStoreObservation) Observe(store content.Store, env source.Env) source.StoreObservation {
	observed := o.Adapter.Observe(store, env)
	if o.unreadable && observed.Name == source.SetupPictureStore {
		observed.Errors = append(observed.Errors, content.StoreError{
			Kind: content.StoreErrorKindUnreadableConfiguration, Locator: source.SetupPictureStore,
			Detail: "picture store configuration could not be read, using the last good catalogue",
		})
	}
	return observed
}
