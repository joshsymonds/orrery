package suite

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/runinfo"
)

// A claim may have its own limit. A named project proof must inherit the check gate limit.
const gateProofLimit = 300

// gateOrdinary is what an ordinary delivery leaves: a reviewed discovery, the check gate under a holder at the pinned
// limit with no command environment, and the named test's execution granted, reviewed and unreserved; and the check
// granted at the pinned size with no run ruling.
func gateOrdinary() ([]gateLaunch, []gateSize) {
	launches := []gateLaunch{
		{Script: "scripts/proof", Action: "discover", Recipe: "greeting", Reviewed: true},
		{Script: "scripts/check", Holder: true, Limit: gateLimitSeconds, Granted: true},
		{
			Script:   "scripts/proof",
			Action:   "run",
			Recipe:   "greeting",
			Holder:   true,
			Limit:    gateLimitSeconds,
			Granted:  true,
			Reviewed: true,
		},
	}
	sizes := []gateSize{gateNodeSize()}
	return launches, sizes
}

// gateEdit changes the ordinary facts, or the events that carry them.
type gateEdit struct {
	launches func([]gateLaunch) []gateLaunch
	sizes    func([]gateSize) []gateSize
	captures func([]gateSize) []gateSize
	events   func([]journeys.Event) []journeys.Event
}

func gateOn(script, action string, edit func(*gateLaunch)) gateEdit {
	return gateEdit{launches: func(ls []gateLaunch) []gateLaunch {
		for i := range ls {
			if ls[i].Script == script && ls[i].Action == action {
				edit(&ls[i])
			}
		}
		return ls
	}}
}

func gateWithout(script, action string) gateEdit {
	return gateEdit{launches: func(ls []gateLaunch) []gateLaunch {
		return slices.DeleteFunc(ls, func(l gateLaunch) bool { return l.Script == script && l.Action == action })
	}}
}

func gateAlso(l gateLaunch) gateEdit {
	return gateEdit{launches: func(ls []gateLaunch) []gateLaunch { return append(ls, l) }}
}

func gateSized(edit func(*gateSize)) gateEdit {
	return gateEdit{sizes: func(ss []gateSize) []gateSize {
		for i := range ss {
			edit(&ss[i])
		}
		return ss
	}}
}

func gateEvents(edit func([]journeys.Event) []journeys.Event) gateEdit {
	return gateEdit{events: edit}
}

// gateFactEvents is the observer's launches and both command_metrics answers, after edit.
func gateFactEvents(t *testing.T, edit gateEdit) []journeys.Event {
	t.Helper()
	launches, sizes := gateOrdinary()
	if edit.launches != nil {
		launches = edit.launches(launches)
	}
	if edit.sizes != nil {
		sizes = edit.sizes(sizes)
	}
	captures := slices.Repeat([]gateSize{{Kind: string(grants.KindNodeCheck), Granted: true}}, 3)
	if edit.captures != nil {
		captures = edit.captures(captures)
	}
	events := []journeys.Event{
		gateEvent(t, gateFactsEvent, launches),
		gateEvent(t, gateSizesEvent, sizes),
		gateEvent(t, captureGrantsEvent, captures),
	}
	if edit.events != nil {
		events = edit.events(events)
	}
	return events
}

func TestGateCaptureAdmission(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func([]gateSize) []gateSize{
		"absent":     func([]gateSize) []gateSize { return nil },
		"missing":    func(s []gateSize) []gateSize { return s[:2] },
		"extra":      func(s []gateSize) []gateSize { return append(s, s[0]) },
		"ungranted":  func(s []gateSize) []gateSize { s[1].Granted = false; return s },
		"ruled":      func(s []gateSize) []gateSize { s[2].Ruled = true; return s },
		"wrong kind": func(s []gateSize) []gateSize { s[0].Kind = string(grants.KindCapture); return s },
	} {
		events := gateFactEvents(t, gateEdit{captures: change})
		if failed := gateFailed(t, gateChecks(events)); !slices.Equal(failed, []string{gateAdmissionCheck}) {
			t.Errorf("%s: failed %v, want only capture admission", name, failed)
		}
	}
}

func gateEvent(t *testing.T, name string, v any) journeys.Event {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	e := gateObserved(name)
	e.Outcome, e.Data = "ok", data
	return e
}

func gateNamed(name string, edit func(*journeys.Event)) gateEdit {
	return gateEvents(func(es []journeys.Event) []journeys.Event {
		for i := range es {
			if es[i].Name == name {
				edit(&es[i])
			}
		}
		return es
	})
}

// gateUnread is name's observation failing, as gateFacts and gateSizes record it.
func gateUnread(name string) gateEdit {
	return gateNamed(name, func(e *journeys.Event) { e.Outcome, e.Data = "failed", nil })
}

// gateFrom is name's facts as source reports them.
func gateFrom(name, source string) gateEdit {
	return gateNamed(name, func(e *journeys.Event) { e.Source = source })
}

// Each control breaks one fact the delivery's real processes leave and must fail exactly the checks named, with every
// other check passing. The ordinary delivery fails none. Maps to v0.86.431 (gate limit lost from the pinned project),
// v0.86.420 (sizing mistaken for a reservation) and v0.86.435 (reviewed command environment missing).
func TestGateVerdict(t *testing.T) {
	limits := []string{gateLimitCheck}
	admission := []string{gateAdmissionCheck}
	environment := []string{gateEnvironmentCheck}
	size := []string{gateSizeCheck}
	facts := []string{gateLimitCheck, gateAdmissionCheck, gateEnvironmentCheck}
	proof := []string{gateLimitCheck, gateAdmissionCheck, gateEnvironmentCheck}
	// The changed-package gate is a check gate too, held to the same policy.
	changed := func(edit func(*gateLaunch)) gateEdit {
		l := gateLaunch{
			Script:  "scripts/check",
			Action:  "changed",
			Holder:  true,
			Limit:   gateLimitSeconds,
			Granted: true,
		}
		edit(&l)
		return gateAlso(l)
	}
	cases := []struct {
		name  string
		fails []string
		edit  gateEdit
	}{
		{"ordinary delivery", nil, gateEdit{}},
		// v0.86.431: the gate's effective limit at launch.
		{"limit unobserved", limits, gateOn("scripts/check", "", func(l *gateLaunch) { l.Limit = 0 })},
		{"engine default limit", limits, gateOn("scripts/check", "", func(l *gateLaunch) { l.Limit = 3600 })},
		{"gate outside a holder", limits, gateOn("scripts/check", "", func(l *gateLaunch) { l.Holder = false })},
		{
			"named proof at a claim limit",
			limits,
			gateOn("scripts/proof", "run", func(l *gateLaunch) { l.Limit = gateProofLimit }),
		},
		{"no gate ran", limits, gateWithout("scripts/check", "")},
		{"one gate at another limit", limits, gateAlso(gateLaunch{
			Script: "scripts/check", Holder: true, Limit: 3600, Granted: true,
		})},
		{"changed gate as well", nil, changed(func(*gateLaunch) {})},
		{"changed gate outside a holder", limits, changed(func(l *gateLaunch) { l.Holder, l.Limit = false, 0 })},
		{"changed gate at another limit", limits, changed(func(l *gateLaunch) { l.Limit = 3600 })},
		{"changed gate ungranted", admission, changed(func(l *gateLaunch) { l.Granted = false })},
		{"changed gate reserved", admission, changed(func(l *gateLaunch) { l.Reserved = true })},
		{"changed gate inherits the environment", environment, changed(func(l *gateLaunch) { l.Reviewed = true })},
		// v0.86.420: ordinary grant, never a Warden reservation.
		{"execution reserved", admission, gateOn("scripts/proof", "run", func(l *gateLaunch) { l.Reserved = true })},
		{"gate reserved", admission, gateOn("scripts/check", "", func(l *gateLaunch) { l.Reserved = true })},
		{"execution ungranted", admission, gateOn("scripts/proof", "run", func(l *gateLaunch) { l.Granted = false })},
		{"gate ungranted", admission, gateOn("scripts/check", "", func(l *gateLaunch) { l.Granted = false })},
		{"execution outside a holder", admission, gateOn("scripts/proof", "run", func(l *gateLaunch) {
			l.Holder = false
		})},
		{"size missing", size, gateSized(func(s *gateSize) { s.Cores, s.Memory = nil, nil })},
		{"size altered", size, gateSized(func(s *gateSize) { s.Memory = new(int64(1)) })},
		{"unexpected ruling", size, gateSized(func(s *gateSize) { s.Ruled = true })},
		{"check ungranted", size, gateSized(func(s *gateSize) { s.Granted = false })},
		{"capture substituted", size, gateSized(func(s *gateSize) { s.Kind = string(grants.KindCapture) })},
		{"other kind", size, gateSized(func(s *gateSize) { s.Kind = string(grants.KindStepGate) })},
		{"no check run", size, gateEdit{sizes: func([]gateSize) []gateSize { return nil }}},
		// v0.86.435: the pinned command environment reaches discovery and execution, and only through the wrapper.
		{"execution unreviewed", environment, gateOn("scripts/proof", "run", func(l *gateLaunch) {
			l.Reviewed = false
		})},
		{"discovery unreviewed", environment, gateOn("scripts/proof", "discover", func(l *gateLaunch) {
			l.Reviewed = false
		})},
		{"gate inherits the environment", environment, gateOn("scripts/check", "", func(l *gateLaunch) {
			l.Reviewed = true
		})},
		{"no discovery", environment, gateWithout("scripts/proof", "discover")},
		{"no named execution", proof, gateWithout("scripts/proof", "run")},
		// The observations themselves.
		{"facts unread", facts, gateUnread(gateFactsEvent)},
		{"facts from a participant", facts, gateFrom(gateFactsEvent, "verifier")},
		{"facts twice", facts, gateEvents(func(es []journeys.Event) []journeys.Event { return append(es, es[0]) })},
		{"facts absent", facts, gateEvents(func(es []journeys.Event) []journeys.Event { return es[1:] })},
		{"sizes unread", size, gateUnread(gateSizesEvent)},
		{"sizes from a participant", size, gateFrom(gateSizesEvent, "planner")},
		{"sizes twice", size, gateEvents(func(es []journeys.Event) []journeys.Event { return append(es, es[1]) })},
		{
			"sizes absent",
			size,
			gateEvents(func(es []journeys.Event) []journeys.Event { return slices.Delete(es, 1, 2) }),
		},
		{"capture metrics unread", admission, gateUnread(captureGrantsEvent)},
		{"capture metrics from participant", admission, gateFrom(captureGrantsEvent, "director")},
		{
			"capture metrics twice",
			admission,
			gateEvents(func(es []journeys.Event) []journeys.Event { return append(es, es[2]) }),
		},
		{"capture metrics absent", admission, gateEvents(func(es []journeys.Event) []journeys.Event { return es[:2] })},
		{"nothing observed", gateRequired(), gateEvents(func([]journeys.Event) []journeys.Event { return nil })},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if failed := gateFailed(t, gateChecks(gateFactEvents(t, c.edit))); !slices.Equal(failed, c.fails) {
				t.Errorf("failed %v, want %v", failed, c.fails)
			}
		})
	}
}

// gateFailed is the names of the failed checks, after checking that checks are gateRequired in order.
func gateFailed(t *testing.T, checks []journeys.Check) []string {
	t.Helper()
	names := make([]string, 0, len(checks))
	var failed []string
	for _, check := range checks {
		names = append(names, check.Name)
		if !check.Pass {
			failed = append(failed, check.Name)
		}
	}
	if !slices.Equal(names, gateRequired()) {
		t.Fatalf("checks %v, want each of %v once in order", names, gateRequired())
	}
	return failed
}

// gateMerged is the ordinary check gate the controller admits for the merge with a moved target.
func gateMerged() gateLaunch {
	return gateLaunch{Script: gateCheckScript, Holder: true, Limit: gateLimitSeconds, Granted: true}
}

// gateNodeSize is one node check run as command_metrics answers it to an ordinary delivery.
func gateNodeSize() gateSize {
	return gateSize{
		Kind: string(grants.KindNodeCheck), Granted: true, Cores: new(gateCores), Memory: new(gateNodeMemory),
	}
}

// gateMoved is what a moving delivery leaves, then edit: gateOrdinary's launches with the controller's check of the
// merge last, and the two check gates' node check runs, the merge's last.
func gateMoved(edit gateEdit) gateEdit {
	return gateEdit{
		launches: func(ls []gateLaunch) []gateLaunch {
			ls = append(ls, gateMerged())
			if edit.launches != nil {
				ls = edit.launches(ls)
			}
			return ls
		},
		sizes: func([]gateSize) []gateSize {
			ss := []gateSize{gateNodeSize(), gateNodeSize()}
			if edit.sizes != nil {
				ss = edit.sizes(ss)
			}
			return ss
		},
		captures: edit.captures,
		events:   edit.events,
	}
}

// The controller admits exactly two check gates, the candidate's and the merge's, each an ordinary node check. A gate
// the release integrator starts itself, a third gate or a missing one fails.
func TestMovementGateVerdict(t *testing.T) {
	t.Parallel()
	limits := []string{gateLimitCheck}
	admission := []string{gateAdmissionCheck}
	environment := []string{gateEnvironmentCheck}
	size := []string{gateSizeCheck}
	merge := func(edit func(*gateLaunch)) gateEdit {
		return gateEdit{launches: func(ls []gateLaunch) []gateLaunch {
			edit(&ls[len(ls)-1])
			return ls
		}}
	}
	mergeSized := func(edit func(*gateSize)) gateEdit {
		return gateEdit{sizes: func(ss []gateSize) []gateSize {
			edit(&ss[len(ss)-1])
			return ss
		}}
	}
	// What the release integrator's own `orrery command run -- scripts/check` left before the controller ran it.
	participant := gateLaunch{Script: gateCheckScript, Granted: true, Reviewed: true}
	cases := []struct {
		name  string
		fails []string
		edit  gateEdit
	}{
		{"moving delivery", nil, gateEdit{}},
		{"merge unchecked", limits, gateEdit{launches: func(ls []gateLaunch) []gateLaunch { return ls[:len(ls)-1] }}},
		{"merge checked twice", limits, gateAlso(gateMerged())},
		{"merge checked by the integrator", slices.Concat(limits, environment), merge(func(l *gateLaunch) {
			*l = participant
		})},
		{"integrator gate attempt as well", slices.Concat(limits, environment), gateAlso(participant)},
		{"merge outside a holder", limits, merge(func(l *gateLaunch) { l.Holder = false })},
		{"merge at another limit", limits, merge(func(l *gateLaunch) { l.Limit = 3600 })},
		{"merge ungranted", admission, merge(func(l *gateLaunch) { l.Granted = false })},
		{"merge reserved", admission, merge(func(l *gateLaunch) { l.Reserved = true })},
		{"merge inherits the environment", environment, merge(func(l *gateLaunch) { l.Reviewed = true })},
		{"no discovery", environment, gateWithout(gateProofScript, gateDiscover)},
		{"execution unreviewed", environment, gateOn(gateProofScript, gateRun, func(l *gateLaunch) {
			l.Reviewed = false
		})},
		{"no named execution", slices.Concat(limits, admission, environment), gateWithout(gateProofScript, gateRun)},
		{"merge unmeasured", size, gateEdit{sizes: func(ss []gateSize) []gateSize { return ss[:1] }}},
		{"third measured gate", size, gateEdit{sizes: func(ss []gateSize) []gateSize {
			return append(ss, gateNodeSize())
		}}},
		{"merge as a capture", size, mergeSized(func(s *gateSize) { s.Kind = string(grants.KindCapture) })},
		{"merge unsized", size, mergeSized(func(s *gateSize) { s.Cores, s.Memory = nil, nil })},
		{"merge sized otherwise", size, mergeSized(func(s *gateSize) { s.Memory = new(gateNodeMemory - 1) })},
		{"merge ruled", size, mergeSized(func(s *gateSize) { s.Ruled = true })},
		{"merge ungranted metric", size, mergeSized(func(s *gateSize) { s.Granted = false })},
		{"facts unread", slices.Concat(limits, admission, environment), gateUnread(gateFactsEvent)},
		{"sizes unread", size, gateUnread(gateSizesEvent)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			failed := gateFailed(t, movementGateChecks(gateFactEvents(t, gateMoved(c.edit))))
			if !slices.Equal(failed, c.fails) {
				t.Errorf("failed %v, want %v", failed, c.fails)
			}
		})
	}
}

// gateTraceOf writes a trace as scripts/record-effect.sh does, with parent the script's parent argv.
func gateTraceOf(argv, parent, env []string) []byte {
	var b strings.Builder
	for _, a := range argv {
		b.WriteString("argv=" + a + "\x00")
	}
	for _, p := range parent {
		b.WriteString("parent=" + p + "\x00")
	}
	b.WriteString("dir=/work/home/.local/state/orrery/step-worktrees/c1\x00")
	for _, e := range env {
		b.WriteString("env=" + e + "\x00")
	}
	return []byte(b.String())
}

// gateHolderArgv is a gate holder's argv with limit, around the script it runs.
func gateHolderArgv(limit, script string) []string {
	return []string{
		"/bin/orrery", "holder", "--session", "evidence-c1", "--state-dir", "/work/home/.local/state/orrery/gates",
		"--gate-limit", limit, "--", "/work/home/project/" + script,
	}
}

// gateDecoy is an inherited value that must never reach the recorded facts.
const gateDecoy = "JOURNEY_DECOY_TOKEN=decoy-7f3a9c"

func TestGateTrace(t *testing.T) {
	runInfo := runinfo.Env + "=/work/home/.local/state/orrery/gates/holders/evidence-c1/run-info"
	reserved := enginehost.GateHolderIDEnv + "=holder-1"
	cases := []struct {
		name  string
		trace []byte
		want  gateLaunch
		gate  bool
	}{
		{"check gate", gateTraceOf([]string{"scripts/check"}, gateHolderArgv("437", "scripts/check"),
			[]string{"HOME=/work/home", runInfo, gateDecoy}),
			gateLaunch{Script: "scripts/check", Holder: true, Limit: 437, Granted: true}, true},
		{"changed gate", gateTraceOf([]string{"scripts/check", "changed"}, gateHolderArgv("437", "scripts/check"),
			[]string{runInfo, gateDecoy}),
			gateLaunch{Script: "scripts/check", Action: "changed", Holder: true, Limit: 437, Granted: true}, true},
		{
			"reserved execution",
			gateTraceOf([]string{"scripts/proof", "run", "greeting"},
				gateHolderArgv("300", "scripts/command-env"), []string{runInfo, reserved, gateReviewedEnv}),
			gateLaunch{
				Script:   "scripts/proof",
				Action:   "run",
				Recipe:   "greeting",
				Holder:   true,
				Limit:    300,
				Granted:  true,
				Reserved: true,
				Reviewed: true,
			},
			true,
		},
		{"plain discovery", gateTraceOf([]string{"scripts/proof", "discover", "greeting"},
			[]string{"/bin/orreryd", "--sessions"}, []string{gateReviewedEnv}),
			gateLaunch{Script: "scripts/proof", Action: "discover", Recipe: "greeting", Reviewed: true}, true},
		{"no parent recorded", gateTraceOf([]string{"scripts/check"}, nil, []string{runInfo}),
			gateLaunch{Script: "scripts/check", Granted: true}, true},
		{"child flag after the separator", gateTraceOf([]string{"scripts/check"},
			[]string{"/bin/orrery", "holder", "--", "scripts/check", "--gate-limit", "9"}, nil),
			gateLaunch{Script: "scripts/check", Holder: true}, true},
		{"wrapper", gateTraceOf([]string{"scripts/command-env", "scripts/proof", "run", "greeting"}, nil, nil),
			gateLaunch{}, false},
		{"publication", gateTraceOf([]string{"scripts/publish", "run", "c1"}, nil, nil), gateLaunch{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, gate, err := gateTrace(c.trace)
			if err != nil || gate != c.gate || got != c.want {
				t.Fatalf("gateTrace = %+v, %v, %v; want %+v, %v", got, gate, err, c.want, c.gate)
			}
			data, err := json.Marshal(got)
			if err != nil || strings.Contains(string(data), "decoy") || strings.Contains(string(data), "/work/") {
				t.Errorf("recorded facts %s keep a traced value", data)
			}
		})
	}
}

func TestGateTraceMalformed(t *testing.T) {
	check := []string{"scripts/check"}
	cases := map[string][]byte{
		"unterminated":      []byte("argv=scripts/check\x00dir=/w"),
		"unknown record":    []byte("argv=scripts/check\x00dir=/w\x00cwd=/w\x00"),
		"two directories":   []byte("argv=scripts/check\x00dir=/w\x00dir=/v\x00"),
		"no argv":           []byte("dir=/w\x00"),
		"proof without act": gateTraceOf([]string{"scripts/proof"}, nil, nil),
		"limit not a count": gateTraceOf(check, gateHolderArgv("forever", "scripts/check"), nil),
		"limit not given":   gateTraceOf(check, []string{"/bin/orrery", "holder", "--gate-limit"}, nil),
		"limit zero":        gateTraceOf(check, gateHolderArgv("0", "scripts/check"), nil),
	}
	for name, trace := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := gateTrace(trace); !errors.Is(err, errGateTrace) {
				t.Errorf("gateTrace error %v, want errGateTrace", err)
			}
		})
	}
}

// gateLaunches reads only gate and proof traces, and one malformed trace fails the whole read.
func TestGateLaunches(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a", gateTraceOf([]string{"scripts/check"}, gateHolderArgv("437", "scripts/check"), nil))
	write("b", gateTraceOf([]string{"scripts/publish", "check", "c1"}, nil, []string{gateReviewedEnv}))
	launches, err := gateLaunches(dir)
	if err != nil || len(launches) != 1 || launches[0].Limit != gateLimitSeconds {
		t.Fatalf("gateLaunches = %+v, %v; want the one check gate", launches, err)
	}
	write("c", []byte("argv=scripts/check\x00"))
	if _, err := gateLaunches(dir); !errors.Is(err, errGateTrace) {
		t.Errorf("gateLaunches error %v, want errGateTrace", err)
	}
	if _, err := gateLaunches(filepath.Join(dir, "absent")); err == nil {
		t.Error("gateLaunches read an absent directory")
	}
}

func TestOrdinaryGateAdmission(t *testing.T) {
	t.Parallel()
	for _, valid := range []bool{true, false} {
		events := gateFactEvents(t, gateSized(func(s *gateSize) {
			if !valid {
				s.Kind = string(grants.KindCapture)
			}
		}))
		for _, check := range gateChecks(events) {
			if check.Name == gateSizeCheck && check.Pass != valid {
				t.Error("wrong admission fact accepted")
			}
		}
	}
}
