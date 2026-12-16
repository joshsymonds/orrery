//go:build measure

package store

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// TestMeasureSessionPersistence reproduces the shape of the Dec 15 burst on
// a disposable store. Measure wall time separately from deterministic gates.
func TestMeasureSessionPersistence(t *testing.T) {
	a, b := traceStore(t)
	manifest := a.definitions(t)[1]
	m := manifest.GetManifest()
	for i := range 12000 {
		m.Sources = append(
			m.Sources,
			&v1.ProofRecord_Input{
				Name:       fmt.Sprintf("internal/directory/package/source%d.go", i),
				Sha256:     strings.Repeat("a", 64),
				Provenance: "checkout",
				State:      traceOK,
			},
		)
	}
	const history = 252
	t.Logf("%d manifests, %d bytes", history, history*proto.Size(manifest))
	var prev int64
	for i := range history {
		manifest.Id = fmt.Sprintf("inventory%d", i)
		prev = a.append(t, a.submission(manifest.Id, prev, manifest)).Sequence
	}
	// A restart loses the in-memory index. Include loading it in the experiment.
	path := filepath.Join(filepath.Dir(filepath.Dir(a.store.proofReads.blobs)), "orrery.db")
	fresh, openErr := Open(t.Context(), path)
	if openErr != nil {
		t.Fatal(openErr)
	}
	t.Cleanup(func() {
		if err := fresh.Close(); err != nil {
			t.Error(err)
		}
	})
	a.store, b.store = fresh, fresh
	errs := make(chan error, 2)
	start := make(chan struct{})
	for idx, f := range []traceFixture{a, b} {
		go func() {
			var last int64
			if idx == 0 {
				last = prev
			}
			<-start
			for i := idx; i < 91; i += 2 {
				r := f.node(fmt.Sprintf("burst%d", i))
				r.Payload = &v1.ProofRecord_Manifest_{
					Manifest: &v1.ProofRecord_Manifest{
						Recipe:            "suite",
						Directory:         ".",
						Argv:              runItem().Capture,
						DeclarationSha256: f.pin.SHA256,
						Digest:            "resolved",
					},
				}
				receipt, err := f.store.AppendProofs(t.Context(), f.submission(r.Id, last, r))
				if err != nil {
					errs <- err
					return
				}
				last = receipt.Sequence
			}
			errs <- nil
		}()
	}
	close(start)
	var sends, events []time.Duration
	for done, n := 0, 0; done < 2 || n < 100; n++ {
		select {
		case err := <-errs:
			if err != nil {
				t.Fatal(err)
			}
			done++
		default:
		}
		id := fmt.Sprintf("message%d", n)
		stamp := time.Now()
		_, _, err := a.store.StoreClientMessage(
			t.Context(),
			ClientMessage{
				ID:        id,
				Device:    "web",
				DeviceSeq: int64(n + 1),
				Kind:      "say",
				Target:    "session:writer",
				Body:      []byte(id),
				State:     "sent",
			},
		)
		if err != nil {
			t.Fatal(err)
		}
		sends = append(sends, time.Since(stamp))
		stamp = time.Now()
		if err = a.store.ApplyEngine(
			t.Context(),
			[]EngineOp{EnginePrompt{ID: "writer", Text: id, PromptID: id, WriteID: id, Sender: PromptSenderOwner}},
			stamp,
		); err != nil {
			t.Fatal(err)
		}
		events = append(events, time.Since(stamp))
		<-time.After(5 * time.Millisecond)
	}
	for key, samples := range map[string][]time.Duration{"receipt": sends, "event": events} {
		slices.Sort(samples)
		t.Logf(
			"%s samples=%d p99=%v max=%v",
			key,
			len(samples),
			samples[(len(samples)*99-1)/100],
			samples[len(samples)-1],
		)
	}
}
