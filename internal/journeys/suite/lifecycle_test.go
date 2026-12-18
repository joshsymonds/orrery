package suite

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/timeline"
)

// controlChecks() names every control the runtime proof requires. The list is
// fixed here, so a control that never ran cannot pass, and scripts/test-journeys
// requires the same names, all passing, in the written report.
func controlChecks() []string {
	return []string{
		"overlap",
		"decoys-planted",
		"environ-clean",
		"network-private",
		"lost-child-report",
		"guard-report",
		"traps-untouched",
		"traps-working",
	}
}

// worldCommands() must each be read in a live world, or a clean scan proves nothing.
func worldCommands() []string { return []string{"journey", "orreryd", "orrery"} }

// controlsReport is the controls' sanitized evidence, written as controls.json
// beside the case reports. It holds command and trap names, never an
// environment, a path or error text.
type controlsReport struct {
	Version  int
	Revision string
	Passed   bool
	Failure  string
	Checks   []journeys.Check
	Worlds   []controlWorld
	Traps    map[string]int
}

type controlWorld struct {
	Name, Mode, Failure string
	Live, Planted       bool
	Commands, Leaked    []string
	Gone                int
	network             string
}

// Hold two worlds at the same point after their real edits and before
// shutdown. They use identical sockets, database, device and session IDs, and
// both launchers carry working decoys for inherited credentials, config, hooks,
// provider paths and destinations. One world is killed there; the other ignores
// a provider failure.
func (r runner) controls(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	rep := controlsReport{Version: 1, Revision: r.revision}
	defer func() {
		if err := writeControls(&rep); err != nil {
			t.Errorf("write controls report: %v", err)
		}
	}()
	// The traps outlive the worlds' context, so a world that fails early cannot
	// disarm them before they are read and proven.
	traps, stopTraps := context.WithTimeout(t.Context(), 90*time.Second+hangGuard)
	defer stopTraps()
	d, err := plantDecoys(traps, t.TempDir())
	if err != nil {
		rep.Failure = "decoys unavailable"
		t.Fatalf("plant decoys: %v", err)
	}
	defer func() {
		if closeErr := d.close(); closeErr != nil {
			t.Errorf("disarm decoys: %v", closeErr)
		}
	}()
	host, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		rep.Failure = "host network unknown"
		t.Fatal(err)
	}
	rep.Worlds = []controlWorld{{Name: "runtime-claude", Mode: "kill"}, {Name: "runtime-codex", Mode: "guard"}}
	var lostChild, guarded bool
	var wg sync.WaitGroup
	ready := make(chan string, len(rep.Worlds))
	release := make(chan struct{})
	for i := range rep.Worlds {
		w := &rep.Worlds[i]
		wg.Go(func() {
			sc := session(strings.TrimPrefix(w.Name, "runtime-"))
			c := &control{plant: d.plant, live: func(root int) {
				w.Live = true
				scan, scanErr := scanEnviron(root, d.markers()...)
				if scanErr != nil {
					t.Errorf("%s world: read environments: %v", w.Mode, scanErr)
				}
				w.Planted, w.Commands, w.Leaked, w.Gone = scan.Planted, scan.Commands, scan.Leaked, scan.Gone
				var netErr error
				if w.network, netErr = worldNetwork(root); netErr != nil {
					t.Errorf("%s world: read network: %v", w.Mode, netErr)
				}
				ready <- w.Mode
				select {
				case <-release:
				case <-ctx.Done():
				}
			}}
			started := time.Now()
			res, runErr := r.launch(ctx, w.Name, w.Mode, c)
			if !w.Live {
				cancel()
			}
			ev, reportErr := timeline.Report(sc, r.revision, res, runErr, time.Since(started))
			w.Failure = ev.Failure
			if w.Mode == "kill" {
				lostChild = errors.Is(runErr, errKilled) && lostChildReported(res.Events, ev, reportErr)
				if !lostChild {
					t.Errorf("lost world did not fail at barrier with its last event: %s", ev.Failure)
				}
				return
			}
			guarded = runErr == nil && !res.Passed && reportErr != nil && !ev.Passed &&
				ev.Failure == "unexpected provider access" && journeys.Verify(sc.Required, res.Checks) == nil
			if !guarded {
				t.Errorf("ignored provider exit did not invalidate an otherwise complete journey: %s", ev.Failure)
			}
		})
	}
	overlap := true
	for range rep.Worlds {
		select {
		case <-ctx.Done():
			overlap = false
		case mode := <-ready:
			t.Logf("%s world reached the live session barrier", mode)
		}
	}
	if !overlap {
		t.Error("worlds failed to overlap")
	}
	close(release)
	wg.Wait()

	untouched := false
	if counts, firedErr := d.fired(); firedErr != nil {
		t.Errorf("read traps: %v", firedErr)
	} else {
		untouched = len(counts) == len(decoyTraps())
		for _, name := range decoyTraps() {
			n, ok := counts[name]
			if !ok || n != 0 {
				untouched = false
				t.Errorf("trap %s armed %v, fired %d times during the worlds", name, ok, n)
			}
		}
	}
	counts, proveErr := d.prove(traps)
	if proveErr != nil {
		t.Errorf("positive control: %v", proveErr)
	}
	rep.Traps = counts

	planted, clean := true, true
	for _, w := range rep.Worlds {
		planted = planted && w.Planted
		read := !slices.ContainsFunc(worldCommands(), func(c string) bool { return !slices.Contains(w.Commands, c) })
		clean = clean && w.Live && read && len(w.Leaked) == 0
		if len(w.Leaked) != 0 {
			t.Errorf("%s world: decoys reached %v", w.Mode, w.Leaked)
		}
	}
	a, b := rep.Worlds[0].network, rep.Worlds[1].network
	rep.Checks = []journeys.Check{
		{Name: "overlap", Pass: overlap},
		{Name: "decoys-planted", Pass: planted},
		{Name: "environ-clean", Pass: clean},
		{Name: "network-private", Pass: a != "" && b != "" && a != b && a != host && b != host},
		{Name: "lost-child-report", Pass: lostChild},
		{Name: "guard-report", Pass: guarded},
		{Name: "traps-untouched", Pass: untouched},
		{Name: "traps-working", Pass: proveErr == nil},
	}
	if err := journeys.Verify(controlChecks(), rep.Checks); err != nil {
		rep.Failure = err.Error()
		t.Error(err)
	}
	rep.Passed = rep.Failure == ""
}

// The killed world's report must say it lost the child and name the last event
// it streamed. The events kept must reach the observation of its real edit.
func lostChildReported(events []journeys.Event, ev timeline.Evidence, err error) bool {
	n := len(events)
	if err == nil || ev.Passed || n == 0 {
		return false
	}
	last := events[n-1]
	edited := slices.ContainsFunc(events, func(e journeys.Event) bool {
		return e.Source == "observer" && e.Name == "after" && e.Phase == "end"
	})
	return edited && ev.Failure == strings.Join([]string{"lost child", last.Source, last.Name, last.Phase}, " ")
}

func writeControls(rep *controlsReport) error {
	dir := os.Getenv("ORRERY_JOURNEY_OUTPUT")
	if dir == "" {
		return nil
	}
	data, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "controls.json"), data, 0o600)
}
