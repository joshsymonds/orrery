package enginehost

import (
	"context"

	"github.com/joshsymonds/orrery/internal/store"
)

// AddRunRuling records no ruling, and returns no id. It lets wardenFakeStore satisfy WardenStore.
func (*wardenFakeStore) AddRunRuling(context.Context, store.RunRuling) (int64, error) {
	return 0, nil
}

// RunRulings returns no rulings.
func (*wardenFakeStore) RunRulings(context.Context, string) ([]store.RunRuling, error) {
	return nil, nil
}

// KnownHangs returns no hang items.
func (*wardenFakeStore) KnownHangs(context.Context, string, int) (store.HangSlice, error) {
	return store.HangSlice{}, nil
}
