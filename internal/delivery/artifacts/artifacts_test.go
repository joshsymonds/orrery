package artifacts_test

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/artifacts"
)

// Journeys 1 and 7 with an accepted package. One retrieval serves three empty stores and nothing is built.
func TestAcceptedBytesReachEveryStoreUnchanged(t *testing.T) {
	s := newSite(t)
	s.store(t)
	service := s.start(t)
	r, err := service.Request(t.Context(), accepted("release-1", input(), program))
	wantPhase(t, r, err, artifacts.Retrieving)

	// Two Designs and a recovery scan can all notice the same obligation.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, advanceErr := service.Advance(t.Context(), r.Key); advanceErr != nil {
				t.Error(advanceErr)
			}
		})
	}
	wg.Wait()
	made, targets := shelves(t, "north", "south", "west")
	for range 2 { // The second time, also from a new controller, sends nothing.
		r, err = s.start(t).Distribute(t.Context(), r.Key, blobOf(program).Digest, targets)
		wantPhase(t, r, err, artifacts.Ready)
	}
	for name, store := range made {
		store.wantProgram(t)
		if n := store.sends.Load(); n != 1 {
			t.Errorf("%s was sent the content %d times", name, n)
		}
	}
	if s.storage.opens.Load() != 1 || s.host.starts != 0 || r.Fetches != 1 || len(r.Builds) != 0 {
		t.Errorf("%d fetches (%d recorded), %d builds (%d recorded)",
			s.storage.opens.Load(), r.Fetches, s.host.starts, len(r.Builds))
	}
	if len(r.Transfers) != 3 {
		t.Fatalf("transfers %v", r.Transfers)
	}
	for _, sent := range r.Transfers {
		if !sent.Verified || sent.Blob != blobOf(program) || sent.Sends != 1 || sent.Sent != int64(len(program)) {
			t.Errorf("transfer %+v", sent)
		}
	}
	file := must(service.Open(t.Context(), r.Key, blobOf(program).Digest))(t)
	defer file.Close()
	if got := string(must(io.ReadAll(file))(t)); got != program {
		t.Errorf("publisher reads %q", got)
	}
}

func TestEachConfigurationBuildsOnce(t *testing.T) {
	s := newSite(t)
	other := input()
	other.Configuration, other.Build = "other", "echo other >out/tool"
	keys := map[string]bool{}
	for _, in := range []artifacts.Input{input(), other} {
		for _, consumer := range []string{"release-1", "release-2"} {
			r, err := s.start(t).Request(t.Context(), request(consumer, in))
			wantPhase(t, r, err, artifacts.Building)
			r, err = s.start(t).Advance(t.Context(), r.Key)
			wantPhase(t, r, err, artifacts.Building)
			keys[r.Key] = true
		}
	}
	if len(keys) != 2 || s.host.starts != 2 {
		t.Fatalf("%d keys and %d builds for two configurations", len(keys), s.host.starts)
	}
	for key := range keys {
		r := s.ledger.read(t, key)
		s.host.finish(t, r.Builds[0].ID, nil)
		r, err := s.start(t).Advance(t.Context(), key)
		wantPhase(t, r, err, artifacts.Ready)
		if len(r.Consumers) != 2 || r.Artifact.Input != r.Input || r.Artifact.Tree != "tree-1" ||
			len(r.Artifact.Evidence) != 1 || r.Artifact.Evidence[0] != "observation-"+r.Builds[0].ID {
			t.Errorf("record %+v with artifact %+v", r, r.Artifact)
		}
	}
}

func TestRequestRefusals(t *testing.T) {
	changed := input()
	changed.Platform = "linux/arm64"
	for name, tc := range map[string]struct {
		prior *artifacts.Request
		edit  func(*artifacts.Request)
		want  error
	}{
		"accepted at another revision": {edit: func(r *artifacts.Request) {
			r.Acceptance.Revision = strings.Repeat("a", 40)
		}, want: artifacts.ErrStale},
		"accepted for another platform": {edit: func(r *artifacts.Request) {
			r.Artifact = accepted("x", changed, program).Artifact
		}, want: artifacts.ErrMismatch},
		"two accepted digests": {
			prior: new(accepted("release-1", input(), program)),
			edit:  func(r *artifacts.Request) { r.Artifact = accepted("x", input(), "different").Artifact },
			want:  artifacts.ErrMismatch,
		},
		"consumer reused": {
			prior: new(request("release-2", input())),
			edit:  func(r *artifacts.Request) { r.Acceptance.Candidate = "another" },
			want:  artifacts.ErrMismatch,
		},
		"accepted bytes during a build": {
			prior: new(request("release-1", input())),
			edit:  func(r *artifacts.Request) { r.Artifact = accepted("x", input(), program).Artifact },
			want:  artifacts.ErrNotReady,
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			if tc.prior != nil {
				must(s.start(t).Request(t.Context(), *tc.prior))(t)
			}
			r := request("release-2", input())
			tc.edit(&r)
			if _, err := s.start(t).Request(t.Context(), r); !errors.Is(err, tc.want) {
				t.Errorf("refusal %v, want %v", err, tc.want)
			}
			if s.host.starts != 0 || s.storage.opens.Load() != 0 {
				t.Error("a refused request had an effect")
			}
		})
	}
	for name, edit := range map[string]func(*artifacts.Request){
		"short revision":  func(r *artifacts.Request) { r.Input.Revision, r.Acceptance.Revision = "abc", "abc" },
		"escaping output": func(r *artifacts.Request) { r.Input.Output = "../tool" },
		"no build":        func(r *artifacts.Request) { r.Input.Build = " " },
		"no candidate":    func(r *artifacts.Request) { r.Acceptance.Candidate = "" },
		"bad digest":      func(r *artifacts.Request) { r.Artifact = &artifacts.Artifact{Input: r.Input} },
	} {
		t.Run(name, func(t *testing.T) {
			r := request("release", input())
			edit(&r)
			s := newSite(t)
			if _, err := s.start(t).Request(t.Context(), r); err == nil {
				t.Error("accepted")
			}
			if entries := must(os.ReadDir(s.ledger.dir))(t); len(entries) != 0 {
				t.Errorf("recorded %v", entries)
			}
		})
	}
}

// Content that is not what was accepted never becomes an artifact, whatever storage says.
func TestCorruptStorageIsRefused(t *testing.T) {
	s := newSite(t)
	s.store(t)
	entries := must(os.ReadDir(s.shelf))(t)
	name := filepath.Join(s.shelf, entries[0].Name())
	if err := errors.Join(
		os.Chmod(name, 0o600),
		os.WriteFile(name, []byte("#!/bin/sh\necho tampered\n"), 0o600),
	); err != nil {
		t.Fatal(err)
	}
	r := must(s.start(t).Request(t.Context(), accepted("release-1", input(), program)))(t)
	r, err := s.start(t).Advance(t.Context(), r.Key)
	wantPhase(t, r, err, artifacts.Failed)
	made, targets := shelves(t, "north")
	if _, err = s.start(t).
		Distribute(t.Context(), r.Key, blobOf(program).Digest, targets); !errors.Is(
		err,
		artifacts.ErrNotReady,
	) {
		t.Errorf("distribution: %v", err)
	}
	if made["north"].sends.Load() != 0 || s.host.starts != 0 {
		t.Error("tampered content was sent or rebuilt")
	}

	// Once storage is repaired, the same accepted artifact is asked for again.
	if err = os.Remove(name); err != nil {
		t.Fatal(err)
	}
	s.store(t)
	must(s.start(t).Request(t.Context(), accepted("release-1", input(), program)))(t)
	r, err = s.start(t).Advance(t.Context(), r.Key)
	wantPhase(t, r, err, artifacts.Ready)
	if r.Fetches != 2 {
		t.Errorf("%d fetches", r.Fetches)
	}
}

// Accepted bytes that storage has lost can come from one build, but only if it reproduces them.
func TestMissingAcceptedBytes(t *testing.T) {
	for name, tc := range map[string]struct {
		accepted string
		want     artifacts.Phase
	}{
		"reproduced": {program, artifacts.Ready},
		"different":  {"an earlier build", artifacts.Failed},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			r := must(s.start(t).Request(t.Context(), accepted("release-1", input(), tc.accepted)))(t)
			r, err := s.start(t).Advance(t.Context(), r.Key)
			wantPhase(t, r, err, artifacts.Building)
			r, err = s.start(t).Advance(t.Context(), r.Key)
			wantPhase(t, r, err, artifacts.Building)
			s.host.finish(t, r.Builds[0].ID, nil)
			r, err = s.start(t).Advance(t.Context(), r.Key)
			wantPhase(t, r, err, tc.want)
			if r.Artifact.Blob != blobOf(tc.accepted) || s.host.starts != 1 {
				t.Errorf("artifact %+v after %d builds", r.Artifact, s.host.starts)
			}
			if tc.want == artifacts.Ready {
				return
			}
			// Asking again finds storage still empty. Another build needs a decision.
			must(s.start(t).Request(t.Context(), accepted("release-1", input(), tc.accepted)))(t)
			r, err = s.start(t).Advance(t.Context(), r.Key)
			wantPhase(t, r, err, artifacts.Failed)
			if s.host.starts != 1 {
				t.Errorf("%d builds", s.host.starts)
			}
		})
	}
}

func TestUncertainBuildWaitsForADecision(t *testing.T) {
	s := newSite(t)
	r := must(s.start(t).Request(t.Context(), request("release-1", input())))(t)
	must(s.start(t).Advance(t.Context(), r.Key))(t)
	first := r.Builds[0].ID
	s.host.finish(t, first, func(o *artifacts.Outcome) {
		o.State, o.ExitCode, o.Detail = artifacts.CommandLost, -1, "Execution lost after acceptance"
	})
	for range 2 {
		r = must(s.start(t).Request(t.Context(), request("release-1", input())))(t)
		r, err := s.start(t).Advance(t.Context(), r.Key)
		wantPhase(t, r, err, artifacts.Uncertain)
	}
	if s.host.starts != 1 || !strings.Contains(s.ledger.read(t, r.Key).Reason, "lost") {
		t.Fatalf("%d builds, reason %q", s.host.starts, r.Reason)
	}
	r, err := s.start(t).Retry(t.Context(), r.Key, first)
	wantPhase(t, r, err, artifacts.Building)
	if _, err = s.start(t).Retry(t.Context(), r.Key, first); !errors.Is(err, artifacts.ErrStale) {
		t.Errorf("a repeated retry: %v", err)
	}
	must(s.start(t).Advance(t.Context(), r.Key))(t)
	s.host.finish(t, r.Builds[1].ID, nil)
	r, err = s.start(t).Advance(t.Context(), r.Key)
	wantPhase(t, r, err, artifacts.Ready)
	if s.host.starts != 2 || r.Builds[0].Phase != artifacts.Uncertain || r.Builds[1].Phase != artifacts.Ready {
		t.Errorf("%d builds: %+v", s.host.starts, r.Builds)
	}
}

func TestBuildResultMustMatchItsInputs(t *testing.T) {
	for name, tc := range map[string]struct {
		build string
		edit  func(*artifacts.Outcome)
		want  string
	}{
		"revision":    {edit: func(o *artifacts.Outcome) { o.Revision = strings.Repeat("b", 40) }, want: "revision"},
		"platform":    {edit: func(o *artifacts.Outcome) { o.Platform = "linux/arm64" }, want: "platform"},
		"environment": {edit: func(o *artifacts.Outcome) { o.Environment = "v2" }, want: "environment"},
		"exit":        {build: "seq 5000; exit 3", want: "exit 3"},
		"no output":   {build: "true", want: "exit 1"},
		"directory":   {build: "mkdir out/tool", want: "exit 1"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			in := input()
			if tc.build != "" {
				in.Build = tc.build
			}
			r := must(s.start(t).Request(t.Context(), request("release-1", in)))(t)
			must(s.start(t).Advance(t.Context(), r.Key))(t)
			s.host.finish(t, r.Builds[0].ID, tc.edit)
			for range 2 {
				var err error
				r, err = s.start(t).Advance(t.Context(), r.Key)
				wantPhase(t, r, err, artifacts.Failed)
			}
			if !strings.Contains(r.Reason, tc.want) || len(r.Reason) > 500 || r.Artifact != nil || s.host.starts != 1 {
				t.Errorf("reason %q, artifact %v, %d builds", r.Reason, r.Artifact, s.host.starts)
			}
		})
	}
}

// The controller can die on either side of the submission.
func TestSubmissionSurvivesALostCommit(t *testing.T) {
	s := newSite(t)
	r := must(s.start(t).Request(t.Context(), request("release-1", input())))(t)
	fault := errors.New("controller stopped")
	s.ledger.refuse = func(artifacts.Record) error { return fault }
	if _, err := s.start(t).Advance(t.Context(), r.Key); !errors.Is(err, fault) {
		t.Fatalf("lost commit: %v", err)
	}
	s.ledger.refuse = nil
	r, err := s.start(t).Advance(t.Context(), r.Key)
	wantPhase(t, r, err, artifacts.Building)
	if s.host.starts != 1 || !r.Builds[0].Submitted {
		t.Fatalf("%d starts, build %+v", s.host.starts, r.Builds[0])
	}

	// A service that forgot a command it had confirmed may have run it.
	delete(s.host.outcomes, r.Builds[0].ID)
	delete(s.host.commands, r.Builds[0].ID)
	r, err = s.start(t).Advance(t.Context(), r.Key)
	wantPhase(t, r, err, artifacts.Uncertain)
	if s.host.starts != 1 {
		t.Errorf("%d starts", s.host.starts)
	}
}

func TestDeadlineDoesNotMoveOnRestart(t *testing.T) {
	s := newSite(t)
	driver, driven := newClock(t)
	s.clock = driven
	late := input()
	late.Configuration = "late"
	bounded, expiring := request("release-1", input()), request("release-1", late)
	bounded.Timeout, expiring.Timeout = time.Hour, time.Hour
	want := driver.Now().Add(time.Hour).UnixMilli()
	r := must(s.start(t).Request(t.Context(), bounded))(t)
	expired := must(s.start(t).Request(t.Context(), expiring))(t)
	if err := driver.Advance(30 * time.Minute); err != nil {
		t.Fatal(err)
	}
	r = must(s.start(t).Advance(t.Context(), r.Key))(t)
	if got := s.host.commands[r.Builds[0].ID].Deadline; got != want || r.Builds[0].Deadline != want {
		t.Errorf("deadline %d (%d recorded), want %d", got, r.Builds[0].Deadline, want)
	}
	if err := driver.Advance(time.Hour); err != nil {
		t.Fatal(err)
	}
	expired, err := s.start(t).Advance(t.Context(), expired.Key)
	wantPhase(t, expired, err, artifacts.Failed)
	if s.host.starts != 1 {
		t.Errorf("%d starts, want none past the deadline", s.host.starts)
	}
}

// A lost reply is settled by reading the store. A store that changed the bytes is reported and leaves the others alone.
func TestDistributionReadsBackEveryStore(t *testing.T) {
	s := newSite(t)
	s.store(t)
	r := must(s.start(t).Request(t.Context(), accepted("release-1", input(), program)))(t)
	digest := blobOf(program).Digest
	made, targets := shelves(t, "good", "silent", "broken")
	if _, err := s.start(t).Distribute(t.Context(), r.Key, digest, targets); !errors.Is(err, artifacts.ErrNotReady) {
		t.Fatalf("before retrieval: %v", err)
	}
	must(s.start(t).Advance(t.Context(), r.Key))(t)
	if _, err := s.start(t).
		Distribute(t.Context(), r.Key, blobOf("other").Digest, targets); !errors.Is(
		err,
		artifacts.ErrStale,
	) {
		t.Fatalf("another digest: %v", err)
	}

	made["silent"].after = func(error) error { return errors.New("connection reset") }
	made["broken"].after = func(error) error {
		entries, err := os.ReadDir(made["broken"].root)
		if err == nil {
			name := filepath.Join(made["broken"].root, entries[0].Name())
			err = errors.Join(os.Chmod(name, 0o600), os.WriteFile(name, []byte("damaged"), 0o600))
		}
		return err
	}
	r, err := s.start(t).Distribute(t.Context(), r.Key, digest, targets)
	if !errors.Is(err, artifacts.ErrMismatch) || !strings.Contains(err.Error(), "broken") ||
		strings.Contains(err.Error(), "silent") {
		t.Errorf("distribution: %v", err)
	}
	for _, sent := range r.Transfers {
		if sent.Verified == (sent.Destination == "broken") {
			t.Errorf("transfer %+v", sent)
		}
	}
	made["broken"].after = nil
	r, err = s.start(t).Distribute(t.Context(), r.Key, digest, targets)
	wantPhase(t, r, err, artifacts.Ready)
	got := fmt.Sprint(made["good"].sends.Load(), made["silent"].sends.Load(), made["broken"].sends.Load())
	if got != "1 1 2" || s.storage.opens.Load() != 1 {
		t.Errorf("sends %s, %d fetches", got, s.storage.opens.Load())
	}
	for _, store := range made {
		store.wantProgram(t)
	}
}

// An unreachable storage settles nothing. Losing the holdings costs one more retrieval and no build.
func TestRetrievalRecovers(t *testing.T) {
	s := newSite(t)
	s.store(t)
	s.storage.fault = errors.New("storage unreachable")
	r := must(s.start(t).Request(t.Context(), accepted("release-1", input(), program)))(t)
	if _, err := s.start(t).Advance(t.Context(), r.Key); !errors.Is(err, s.storage.fault) {
		t.Fatalf("unreachable storage: %v", err)
	}
	if got := s.ledger.read(t, r.Key); !got.Outstanding() || got.Fetches != 1 {
		t.Fatalf("record %+v", got)
	}
	s.storage.fault = nil
	r, err := s.start(t).Advance(t.Context(), r.Key)
	wantPhase(t, r, err, artifacts.Ready)

	s.holdings = t.TempDir()
	made, targets := shelves(t, "north")
	r, err = s.start(t).Distribute(t.Context(), r.Key, blobOf(program).Digest, targets)
	wantPhase(t, r, err, artifacts.Ready)
	made["north"].wantProgram(t)
	if r.Fetches != 3 || s.host.starts != 0 {
		t.Errorf("%d fetches, %d builds", r.Fetches, s.host.starts)
	}
}

// The controller can die after it has recorded a result and before it has cleaned up, or before it has recorded one.
func TestCollectionSurvivesACrash(t *testing.T) {
	s := newSite(t)
	r := must(s.start(t).Request(t.Context(), request("release-1", input())))(t)
	r = must(s.start(t).Advance(t.Context(), r.Key))(t)
	s.host.finish(t, r.Builds[0].ID, nil)
	fault := errors.New("controller stopped")
	s.ledger.refuse = func(next artifacts.Record) error {
		if next.Phase == artifacts.Ready {
			return fault
		}
		return nil
	}
	if _, err := s.start(t).Advance(t.Context(), r.Key); !errors.Is(err, fault) {
		t.Fatalf("lost result: %v", err)
	}
	s.ledger.refuse = nil
	r, err := s.start(t).Advance(t.Context(), r.Key)
	wantPhase(t, r, err, artifacts.Ready)

	left := filepath.Join(s.staging, r.Builds[0].ID)
	if err = os.WriteFile(left, []byte(program), 0o600); err != nil {
		t.Fatal(err)
	}
	must(s.start(t).Advance(t.Context(), r.Key))(t)
	if _, err = os.Stat(left); !errors.Is(err, os.ErrNotExist) || s.host.starts != 1 {
		t.Errorf("staged output: %v after %d builds", err, s.host.starts)
	}
}
