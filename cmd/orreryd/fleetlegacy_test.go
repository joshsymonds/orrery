package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

const legacyClass = `[[classes]]
name = "kilns"
address = "{name}.example.test:7443"
reach = ["ultraviolet"]
launcher = "ultraviolet"
launch = ["fire", "--spot-only"]
retire = ["cool", "--idle"]
list = ["inventory", "kilns"]
limit = 423
most = 1
`

const legacyLaunch = `{"status":"done","choice":"launch","class":"kilns","reason":"demand","nextLook":17}`

type legacyLauncher struct {
	*spotProvider
	end     <-chan struct{}
	session string
	live    string
}

type legacyHeld struct {
	spotHeld
	end <-chan struct{}
}

func (h legacyHeld) Wait() error {
	<-h.end
	return nil
}

func (l *legacyLauncher) Command(_ context.Context, call hostexec.CommandCall) ([]byte, error) {
	l.calls = append(l.calls, strings.Join(call.Argv, " "))
	switch {
	case slices.Equal(call.Argv, []string{"inventory", "kilns"}):
		return []byte(l.live), nil
	case l.live != "" && slices.Equal(call.Argv, []string{"cool", "--idle", l.live}):
		l.live = ""
		return nil, nil
	default:
		return nil, fmt.Errorf("unexpected legacy command %q", call.Argv)
	}
}

func (l *legacyLauncher) Launch(_ context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	l.calls = append(
		l.calls,
		fmt.Sprintf("held launch: %s %s (limit %s)", cfg.Path, strings.Join(cfg.Args, " "), cfg.Limit),
	)
	if l.session != "" || !strings.HasPrefix(cfg.Session, "kilns-launch-") || cfg.Path != "fire" ||
		!slices.Equal(cfg.Args, []string{"--spot-only"}) || cfg.Limit != 423*time.Second {
		l.t.Errorf("unexpected held launch: %+v", cfg)
		return nil, fmt.Errorf("unexpected launch of %s", cfg.Session)
	}
	l.session = cfg.Session
	return legacyHeld{end: l.end}, nil
}

func (l *legacyLauncher) Reattach(context.Context, string, string) (hostexec.Held, error) {
	l.calls = append(l.calls, "reattach")
	return nil, context.DeadlineExceeded
}

func (l *legacyLauncher) ExitRecord(dir string) (hostexec.Exit, bool) {
	if filepath.Base(dir) != l.session {
		l.t.Errorf("exit read from wrong holder: %s", dir)
	}
	l.live = "ember"
	return hostexec.Exit{Stdout: l.live}, true
}

func (*legacyLauncher) Clear(context.Context, string) error { return nil }

func startLegacyFleet(s *spotTest, routing hostexec.Map) {
	s.t.Helper()
	writeRoutingFile(s.t, filepath.Join(s.config, "orrery", "classes.toml"), legacyClass)
	getenv := func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return s.config
		}
		return ""
	}
	ctx, dir := s.t.Context(), filepath.Dir(s.path)
	s.h = &sessionHost{controllerHosts: routing, intervals: s.clock}
	s.h.startFleet(ctx, classesWiringHost, s.st, dir, getenv, productionFleetInputs(), s.logger)
	if s.h.legacyFleet || s.h.capacity != nil || s.h.pools == nil || s.h.broker.Status().ClassesErr != "" {
		s.t.Fatal("expected an unbound, observation-only production start")
	}
	// Explicit historical fixture, not a fallback selectable by private inputs.
	s.h.legacyFleet = true
	s.h.startFleetWarden(ctx, s.st, s.steps, wardenOwner{logger: s.logger}, classesWiringHost, dir,
		func(context.Context) (string, error) { return fleetWiringHome, nil }, getenv, s.clock.After, s.logger)
}

func legacyRule(s *spotTest, result string) {
	s.t.Helper()
	if issues := s.board.ReturnCheck(s.t.Context(), json.RawMessage(result)); len(issues) != 0 {
		s.t.Fatalf("legacy return %s rejected: %v", result, issues)
	}
	s.steps.end(s.id, result)
	if alarm := <-s.clock.alarms; alarm.delay != 17*time.Second {
		s.t.Fatalf("unexpected look after %s: %s", result, alarm.delay)
	}
}

func TestFleetR8_LegacyCoexistence(t *testing.T) {
	t.Run("pre-cutover private class", func(t *testing.T) {
		s := newSpotTest(t)
		end := make(chan struct{})
		finish := sync.OnceFunc(func() { close(end) })
		defer finish()
		launcher := &legacyLauncher{spotProvider: s.spotProvider, end: end}
		startLegacyFleet(s, hostexec.Map{classesWiringHost: launcher})
		s.wake()
		s.step()
		legacyRule(s, legacyLaunch)
		rows, err := s.st.FleetHosts(t.Context())
		if err != nil || len(rows) != 1 || rows[0].Name != launcher.session ||
			rows[0].State != store.FleetHostLaunching ||
			s.h.broker.FleetBoard().Classes[0].Launching != 1 {
			t.Fatalf("missing held reservation: %v %v", rows, err)
		}

		// A fresh list still says empty. The holder itself occupies the only place.
		s.wake()
		s.step()
		legacyRule(s, legacyLaunch)
		want := []string{
			"inventory kilns", "held launch: fire --spot-only (limit 7m3s)", "inventory kilns",
			"inventory kilns", "cool --idle ember",
		}
		if !slices.Equal(s.calls, want[:3]) {
			t.Fatalf("at maximum: %v", s.calls)
		}
		finish()
		const refusal = "launch refused: class kilns has 1 machines up or launching, and its most is 1"
		s.step("launch ended", refusal)
		t.Logf("checked class maximum refusal: %s; no second launch", refusal)
		board := s.h.broker.FleetBoard()
		if len(board.Machines) != 1 || board.Machines[0].Name != "ember" || board.Machines[0].Runs != 0 ||
			board.Classes[0].Live != 1 || board.Classes[0].Launching != 0 {
			t.Fatalf("expected idle instance: %+v", board)
		}
		legacyRule(s, `{"status":"done","choice":"retire","instance":"ember","reason":"idle","nextLook":17}`)
		if !slices.Equal(s.calls, want) || launcher.live != "" || s.h.broker.FleetBoard().Classes[0].Live != 0 {
			t.Fatalf("legacy calls or retirement: %v %+v", s.calls, s.h.broker.FleetBoard())
		}
		t.Logf("checked legacy list, held launch and idle retire: %s", strings.Join(s.calls, " -> "))
	})

	t.Run("failed holder recovery", func(t *testing.T) {
		s := newSpotTest(t)
		row := store.FleetHost{
			Class:  "kilns",
			Name:   "unresolved",
			State:  store.FleetHostLaunching,
			Listed: s.clock.Now(),
		}
		if err := s.st.PutFleetHost(t.Context(), row); err != nil {
			t.Fatal(err)
		}
		startLegacyFleet(s, hostexec.Map{classesWiringHost: &legacyLauncher{spotProvider: s.spotProvider}})
		s.wake()
		s.step()
		if issues := s.board.ReturnCheck(t.Context(), json.RawMessage(legacyLaunch)); len(issues) == 0 {
			t.Fatal("authorized launch after holder recovery failed")
		}
		s.steps.end(s.id, legacyLaunch)
		<-s.clock.alarms
		rows, err := s.st.FleetHosts(t.Context())
		if err != nil || len(rows) != 1 || rows[0].State != store.FleetHostLaunching ||
			!slices.Equal(s.calls, []string{"reattach"}) {
			t.Fatalf("unresolved holder lost or legacy dispatch: %v %v %v", rows, err, s.calls)
		}
	})

	t.Run("partial managed inputs", func(t *testing.T) {
		s := newSpotTest(t)
		s.inputs = productionFleetInputs()
		s.inputs.authority.Class = s.class // The private slot is missing.
		s.start()
		s.wake()
		s.step()
		s.blocked("launch", "retire")
		s.steps.end(s.id, `{"status":"done","choice":"launch","class":"gates","reason":"demand","nextLook":17}`)
		if alarm := <-s.clock.alarms; alarm.delay != 17*time.Second || len(s.calls) != 0 {
			t.Fatalf("partial binding fell back to legacy: %v", s.calls)
		}
	})

	t.Run("restored protected slot", func(t *testing.T) {
		s := newSpotTest(t)
		s.start() // Establish a durable binding with the synthetic private inputs.
		before := len(s.calls)
		s.inputs = productionFleetInputs()
		s.start()
		owners, err := s.h.broker.CapacityOwners(spotKey)
		if err != nil || !owners.Closed {
			t.Fatalf("lost slot protection: %v %+v", err, owners)
		}
		s.step("private provider unavailable")
		s.blocked("launch", "retire")
		// Bypass the checker. A managed rejection must request fresh judgment,
		// not dispatch against the still configured private class.
		s.steps.end(s.id, `{"status":"done","choice":"launch","class":"gates","reason":"demand","nextLook":17}`)
		retry := <-s.clock.alarms
		retry.fire <- s.clock.Now()
		s.step()
		s.rule("wait")
		if len(s.calls) != before || s.head().Pending != nil {
			t.Fatalf("dispatch without binding: %v", s.calls[before:])
		}
		t.Logf(
			"restored protected slot %s without private authority: zero legacy effects (%d calls)",
			spotKey,
			len(s.calls)-before,
		)
	})
}
