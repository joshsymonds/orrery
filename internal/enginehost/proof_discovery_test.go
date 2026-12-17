package enginehost

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestConcurrentRecipeDiscovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var d RecipeDiscovery
		var calls atomic.Int32
		gate := make(chan struct{})
		measure := func(ctx context.Context) (*v1.ProofRecord_Manifest, error) {
			calls.Add(1)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-gate:
				return &v1.ProofRecord_Manifest{Tree: "original"}, nil
			}
		}
		first, cancel := context.WithCancel(t.Context())
		defer cancel()
		end := make(chan error, 1)
		go func() { _, err := d.resolve(first, "suite", measure); end <- err }()
		synctest.Wait()
		results := make(chan *v1.ProofRecord_Manifest, 5)
		for range 5 {
			go func() {
				m, err := d.resolve(t.Context(), "suite", measure)
				if err != nil {
					t.Error(err)
				}
				results <- m
			}()
		}
		synctest.Wait()
		cancel()
		if err := <-end; !errors.Is(err, context.Canceled) {
			t.Fatalf("first caller %v", err)
		}
		close(gate)
		for range 5 {
			m := <-results
			if m.GetTree() != "original" {
				t.Fatalf("aliased result %v", m)
			}
			m.Tree = "changed"
		}
		if calls.Load() != 1 {
			t.Errorf("%d measurements", calls.Load())
		}
		if _, err := d.resolve(t.Context(), "suite", measure); err != nil || calls.Load() != 2 {
			t.Error("live recheck lost", err)
		}
	})
}
