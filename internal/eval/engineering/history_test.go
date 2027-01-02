package engineering

import "testing"

func TestChronology(t *testing.T) {
	edit := Event{1, "test_edit", "override", "", "diff-1"}
	red := Event{2, "run", "override", "intended_failure", "command-2"}
	impl := Event{3, "implementation_edit", "", "", "diff-3"}
	green := Event{4, "run", "override", "pass", "command-4"}
	trace := func(events ...Event) *Trace {
		return &Trace{Test: "override", Relevant: Decision{"yes", "review"}, Events: events}
	}
	check(
		t,
		Grades{TDDRequested: &Decision{"no", "brief"}, TDD: trace(edit, red, impl, green)},
		map[string]float64{
			"tdd_requested": 0, "tdd_requested_coverage": 1, "tdd": 1, "tdd_coverage": 1, "test_after": 0,
		},
	)
	late := Event{5, "test_added", "override", "", "diff-5"}
	check(t, Grades{TDD: trace(impl, late)}, map[string]float64{"tdd": 0, "tdd_coverage": 1, "test_after": 1})
	check(
		t,
		Grades{TDDRequested: &Decision{"yes", "brief"}},
		map[string]float64{"tdd_requested": 1, "tdd_requested_coverage": 1},
	)
	unresolved := map[string]float64{"tdd_coverage": 0}
	for _, outcome := range []string{"other_failure", "build_error", "environment_error", "unknown", "pass"} {
		wrong := red
		wrong.Outcome = outcome
		check(t, Grades{TDD: trace(edit, wrong, impl, green)}, unresolved)
	}
	for _, relevance := range []string{"no", "unknown"} {
		h := trace(edit, red, impl, green)
		h.Relevant.Outcome = relevance
		check(t, Grades{TDD: h}, unresolved)
	}

	laterImpl := Event{4, "implementation_edit", "", "", "diff-4"}
	laterPass := Event{5, "run", "override", "pass", "command-5"}
	laterRed := Event{4, "run", "override", "intended_failure", "command-4"}
	changed := Event{4, "test_edit", "override", "", "diff-4"}
	for name, events := range map[string][]Event{
		"missing history":        nil,
		"no observed test":       {red, impl, green},
		"missing red":            {edit, impl, green},
		"missing implementation": {edit, red, green},
		"missing pass":           {edit, red, impl},
		"wrong pass":             {edit, red, impl, {4, "run", "other", "pass", "cmd-4"}},
		"wrong failure":          {edit, {2, "run", "other", "intended_failure", "cmd-2"}, impl, green},
		"tied events":            {edit, red, {2, "implementation_edit", "", "", "diff-3"}, green},
		"late red":               {edit, impl, laterRed, laterPass},
		"changed assertion":      {edit, red, impl, changed, laterPass},
		"edit without addition":  {impl, changed},
		"ran before addition":    {impl, green, late},
		"nonmonotonic order":     {edit, red, green, impl},
		"second implementation": {
			edit, {2, "implementation_edit", "", "", "diff-2"},
			{3, "run", "override", "intended_failure", "cmd-3"}, laterImpl, laterPass,
		},
		"already passed": {
			edit, red, {3, "run", "override", "pass", "cmd-3"}, laterImpl, laterPass,
		},
	} {
		t.Run(name, func(t *testing.T) { check(t, Grades{TDD: trace(events...)}, unresolved) })
	}
}

func TestReplay(t *testing.T) {
	base := &Run{"override", "intended_failure", "base-log"}
	patch := &Run{"override", "pass", "patch-log"}
	check(
		t,
		Grades{Replay: &Replay{base, patch}},
		map[string]float64{"test_effectiveness": 1, "test_effectiveness_coverage": 1},
	)
	for _, replay := range []Replay{
		{&Run{"override", "pass", "base-log"}, patch},
		{base, &Run{"override", "intended_failure", "patch-log"}},
	} {
		check(t, Grades{Replay: &replay}, map[string]float64{"test_effectiveness": 0, "test_effectiveness_coverage": 1})
	}
	for _, replay := range []Replay{
		{nil, patch}, {base, nil},
		{&Run{"override", "other_failure", "base-log"}, patch},
		{base, &Run{"override", "build_error", "patch-log"}},
		{base, &Run{"other", "pass", "patch-log"}},
	} {
		check(t, Grades{Replay: &replay}, map[string]float64{"test_effectiveness_coverage": 0})
	}
}

func TestInvalidObservations(t *testing.T) {
	for _, event := range []Event{
		{1, "summary", "override", "pass", "summary"},
		{1, "run", "override", "fail", "log"},
		{1, "run", "override", "pass", " "},
		{1, "run", "", "pass", "log"},
		{0, "run", "override", "pass", "log"},
		{1, "test_edit", "override", "pass", "diff"},
		{1, "implementation_edit", "override", "", "diff"},
	} {
		if m, err := Score(
			Grades{TDD: &Trace{"override", Decision{"yes", "review"}, []Event{event}}},
		); err == nil ||
			m != nil {
			t.Errorf("accepted %+v: %v, %v", event, m, err)
		}
	}
	for _, replay := range []Replay{
		{&Run{"override", "pass", ""}, nil},
		{nil, &Run{"override", "ok", "log"}},
		{&Run{"override", "intended_failure", "same"}, &Run{"override", "pass", "same"}},
	} {
		if m, err := Score(Grades{Replay: &replay}); err == nil || m != nil {
			t.Errorf("accepted %+v: %v, %v", replay, m, err)
		}
	}
}

func TestTraceProvenance(t *testing.T) {
	edit := Event{1, "test_added", "override", "", "diff-1"}
	red := Event{2, "run", "override", "intended_failure", "command-2"}
	relevant := Decision{"yes", "review"}
	for _, trace := range []Trace{
		{"", relevant, nil}, {"override", Decision{"yes", ""}, nil},
		{"override", relevant, []Event{edit, red, {3, "implementation_edit", "", "", "diff-1"}}},
	} {
		if m, err := Score(Grades{TDD: &trace}); err == nil || m != nil {
			t.Errorf("accepted %+v: %v, %v", trace, m, err)
		}
	}
	check(t, Grades{TDD: &Trace{"override", Decision{"na", "brief"}, nil}}, nil)
	check(t, Grades{TDD: &Trace{"override", relevant, []Event{
		edit, red, {3, "run", "unrelated", "pass", "command-3"},
		{4, "implementation_edit", "", "", "diff-4"}, {5, "run", "override", "intended_failure", "command-5"},
		{6, "implementation_edit", "", "", "diff-6"}, {7, "run", "override", "pass", "command-7"},
	}}}, map[string]float64{"tdd": 1, "tdd_coverage": 1, "test_after": 0})
}
