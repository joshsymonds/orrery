package yield

import (
	"encoding/json/v2"
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

func scored(t *testing.T, s Study) []Row {
	t.Helper()
	rows, err := Score(s)
	if err != nil || len(rows) != len(s.Reviews) {
		t.Fatalf("Score returned %d rows for %d reviews, err %v", len(rows), len(s.Reviews), err)
	}
	return rows
}

func checkRow(t *testing.T, got, want Row) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		actual, _ := json.Marshal(got)
		expected, _ := json.Marshal(want)
		t.Errorf("got  %s\nwant %s", actual, expected)
	}
}

func TestPooledYield(t *testing.T) {
	s := Study{
		Clean: "no",
		Issues: []Issue{
			{"shared", "controls", "yes", "  test\nlog  ", false},
			{"solo", "controls", "yes", "proof", false},
			{"minor", "controls", "no", "trace", true},
			{"open", "controls", "unknown", "trace", true},
			{"missed", "controls", "yes", "trace", true},
			{"elsewhere", "rigidity", "yes", "trace", false},
		},
		Reviews: []Review{
			{ID: "b", Profile: "second", Axis: "controls", SummaryDemand: "no", SummaryEvidence: "no request",
				Findings: []Finding{
					{"1", "shared", "yes", "yes", "unknown", "no", "check", ""},
				}},
			{ID: "a", Profile: "first", Axis: "controls", SummaryDemand: "yes", SummaryEvidence: "imposes limit",
				WallMS: 101, RoutedUSD: new(0.25), Findings: []Finding{
					{"1", "shared", "yes", "yes", "yes", "no", "check", ""},
					{"2", "solo", "yes", "yes", "yes", "no", "check", ""},
					{"3", "solo", "yes", "yes", "no", "yes", "check", ""},
					{"4", "minor", "yes", "no", "no", "no", "check", ""},
					{"5", "open", "yes", "unknown", "unknown", "no", "check", ""},
					{"6", "elsewhere", "yes", "yes", "yes", "no", "check", ""},
					{"7", "elsewhere", "yes", "yes", "no", "unknown", "check", ""},
					{"8", "", "no", "unknown", "no", "yes", "refuted", ""},
					{"9", "", "unknown", "unknown", "unknown", "unknown", "missing source", ""},
				}},
		},
	}
	rows := scored(t, s)
	checkRow(t, rows[0], Row{
		ID: "a", Profile: "first", Axis: "controls", Clean: "no", SummaryDemand: "yes",
		Submitted: 9, Supported: 7, Unsupported: 1, Unresolved: 1, Duplicates: 2, OtherAxis: 2,
		Actionable: 3, UnknownActionable: 2, Material: 5, UnknownMaterial: 3,
		Demands: 3, UnknownDemand: 2, Precision: new(5.0 / 6), Actionability: new(3.0 / 7),
		Hits: 4, Issues: 5, UniqueHits: 3, PooledRecall: new(0.8),
		MaterialHits: 2, MaterialIssues: 3, MaterialRecall: new(2.0 / 3),
		UnknownMaterialHits: 1, UnknownMaterialIssues: 1,
		LeaveOneOutHits: 3, LeaveOneOutIssues: 4, LeaveOneOutRecall: new(0.75),
		WallMS: 101, RoutedUSD: new(0.25), WallMSPerMaterialHit: new(50.5), RoutedUSDPerMaterialHit: new(0.125),
	})
	checkRow(t, rows[1], Row{
		ID: "b", Profile: "second", Axis: "controls", Clean: "no", SummaryDemand: "no",
		Submitted: 1, Supported: 1, UnknownActionable: 1, Material: 1, Precision: new(1.0),
		Hits: 1, Issues: 5, PooledRecall: new(0.2),
		MaterialHits: 1, MaterialIssues: 3, MaterialRecall: new(1.0 / 3), UnknownMaterialIssues: 1,
		LeaveOneOutHits: 1, LeaveOneOutIssues: 5, LeaveOneOutRecall: new(0.2),
		WallMSPerMaterialHit: new(0.0),
	})
	if s.Reviews[0].ID != "b" {
		t.Fatal("Score reordered the input")
	}
	slices.Reverse(s.Reviews)
	slices.Reverse(s.Issues)
	slices.Reverse(s.Reviews[0].Findings)
	if !reflect.DeepEqual(rows, scored(t, s)) {
		t.Fatal("scores depend on input order")
	}
}

func TestNoiseDoesNotGrowPool(t *testing.T) {
	s := Study{
		Clean:  "no",
		Issues: []Issue{{"i", "controls", "no", "proof", false}},
		Reviews: []Review{
			{ID: "a", Profile: "one", Axis: "controls", SummaryDemand: "no", SummaryEvidence: "no request",
				Findings: []Finding{
					{"1", "i", "yes", "no", "no", "no", "proof", ""},
				}},
		},
	}
	baseline := scored(t, s)[0]
	s.Reviews = append(s.Reviews, Review{
		ID: "b", Profile: "two", Axis: "controls", SummaryDemand: "unknown", Findings: []Finding{
			{"1", "", "no", "yes", "no", "yes", "refuted", ""},
			{"2", "", "no", "unknown", "unknown", "yes", "refuted", ""},
			{"3", "", "unknown", "yes", "unknown", "unknown", "no reproduction", ""},
		},
	})
	rows := scored(t, s)
	checkRow(t, rows[0], baseline)
	checkRow(t, rows[1], Row{
		ID: "b", Profile: "two", Axis: "controls", Clean: "no", SummaryDemand: "unknown",
		Submitted: 3, Unsupported: 2, Unresolved: 1, Material: 2, UnknownMaterial: 1,
		UnknownActionable: 2, Demands: 2, UnknownDemand: 2, Precision: new(0.0), Actionability: new(0.0),
		Issues: 1, PooledRecall: new(0.0), LeaveOneOutIssues: 1, LeaveOneOutRecall: new(0.0),
	})
}

func TestDistinctPrecision(t *testing.T) {
	s := Study{
		Clean:  "no",
		Issues: []Issue{{"i", "controls", "yes", "proof", false}},
		Reviews: []Review{{
			ID: "r", Profile: "one", Axis: "controls", SummaryDemand: "unknown",
			Findings: []Finding{
				{"a", "i", "yes", "yes", "yes", "no", "proof", ""},
				{"b", "", "no", "no", "no", "yes", "refuted", "c"},
				{"c", "", "no", "no", "no", "no", "refuted", ""},
			},
		}},
	}
	want := Row{
		ID: "r", Profile: "one", Axis: "controls", Clean: "no", SummaryDemand: "unknown",
		Submitted: 3, Supported: 1, Unsupported: 2, Duplicates: 1, Precision: new(0.5),
		Actionable: 1, Actionability: new(1.0 / 3), Material: 1, Demands: 1, UnknownDemand: 1,
		Hits: 1, Issues: 1, UniqueHits: 1, PooledRecall: new(1.0),
		MaterialHits: 1, MaterialIssues: 1, MaterialRecall: new(1.0), WallMSPerMaterialHit: new(0.0),
	}
	checkRow(t, scored(t, s)[0], want)
	r := &s.Reviews[0]
	r.Findings = append(r.Findings,
		Finding{"d", "i", "yes", "yes", "yes", "no", "proof", ""},
		Finding{"e", "", "no", "no", "no", "no", "refuted", "c"},
	)
	slices.Reverse(r.Findings)
	want.Submitted, want.Supported, want.Unsupported, want.Duplicates = 5, 2, 3, 3
	want.Actionable, want.Actionability, want.Material = 2, new(0.4), 2
	checkRow(t, scored(t, s)[0], want)
}

func TestInvalidDuplicateOf(t *testing.T) {
	for name, links := range map[string]map[string]string{
		"missing":          {"a": "missing"},
		"other review":     {"a": "elsewhere"},
		"self":             {"a": "a"},
		"cycle":            {"a": "b", "b": "a"},
		"chain":            {"a": "b", "b": "c"},
		"supported source": {"d": "a"},
		"supported target": {"a": "d"},
		"unknown source":   {"e": "a"},
		"unknown target":   {"a": "e"},
	} {
		t.Run(name, func(t *testing.T) {
			s := Study{
				Clean:  "no",
				Issues: []Issue{{"i", "controls", "yes", "proof", false}},
				Reviews: []Review{
					{ID: "r", Profile: "one", Axis: "controls", SummaryDemand: "unknown", Findings: []Finding{
						{"a", "", "no", "no", "no", "no", "refuted", links["a"]},
						{"b", "", "no", "no", "no", "no", "refuted", links["b"]},
						{"c", "", "no", "no", "no", "no", "refuted", ""},
						{"d", "i", "yes", "yes", "no", "no", "proof", links["d"]},
						{"e", "", "unknown", "no", "no", "no", "missing source", links["e"]},
					}},
					{ID: "s", Profile: "two", Axis: "controls", SummaryDemand: "unknown", Findings: []Finding{
						{"elsewhere", "", "no", "no", "no", "no", "refuted", ""},
					}},
				},
			}
			if rows, err := Score(s); err == nil || rows != nil {
				t.Errorf("got %v, %v, want no rows and an error", rows, err)
			}
		})
	}
}

func TestWithdrawEntireProfile(t *testing.T) {
	s := Study{
		Clean: "unknown",
		Issues: []Issue{
			{"alone", "controls", "yes", "proof", false},
			{"indirect", "controls", "no", "proof", false},
			{"retained", "controls", "yes", "proof", false},
		},
		Reviews: []Review{
			{ID: "a", Profile: "one", Axis: "controls", SummaryDemand: "no", SummaryEvidence: "no request",
				RoutedUSD: new(0.0),
				Findings: []Finding{
					{"1", "alone", "yes", "yes", "yes", "no", "check", ""},
					{"2", "retained", "yes", "yes", "yes", "no", "check", ""},
				}},
			{ID: "b", Profile: "one", Axis: "rigidity", SummaryDemand: "no", SummaryEvidence: "no request",
				Findings: []Finding{
					{"1", "alone", "yes", "yes", "yes", "no", "check", ""},
					{"2", "indirect", "yes", "no", "yes", "no", "check", ""},
				}},
			{ID: "c", Profile: "two", Axis: "performance", SummaryDemand: "no", SummaryEvidence: "no request",
				Findings: []Finding{
					{"1", "retained", "yes", "yes", "yes", "no", "check", ""},
				}},
		},
	}
	rows := scored(t, s)
	a := rows[0]
	if a.Hits != 2 || a.Issues != 3 || a.UniqueHits != 2 || a.LeaveOneOutHits != 1 || a.LeaveOneOutIssues != 1 ||
		a.LeaveOneOutRecall == nil || *a.LeaveOneOutRecall != 1 ||
		a.RoutedUSDPerMaterialHit == nil || *a.RoutedUSDPerMaterialHit != 0 {
		t.Errorf("unexpected retained pool %+v", a)
	}
	for _, r := range rows[1:] {
		if r.OtherAxis != r.Submitted || r.Hits != 0 || r.UniqueHits != 0 || r.MaterialHits != 0 ||
			r.PooledRecall != nil || r.MaterialRecall != nil || r.WallMSPerMaterialHit != nil || r.LeaveOneOutRecall != nil {
			t.Errorf("off-axis credit %+v", r)
		}
	}
	s.Reviews = s.Reviews[:2]
	a = scored(t, s)[0]
	if a.LeaveOneOutIssues != 0 || a.LeaveOneOutHits != 0 || a.LeaveOneOutRecall != nil {
		t.Errorf("withdrawal left self-contributions %+v", a)
	}
}

func TestSilenceAndNoReferences(t *testing.T) {
	s := Study{Clean: "unknown", Reviews: []Review{
		{ID: "empty", Profile: "one", Axis: "controls", SummaryDemand: "no", SummaryEvidence: "no request",
			RoutedUSD: new(0.5)},
	}}
	want := Row{
		ID:            "empty",
		Profile:       "one",
		Axis:          "controls",
		SummaryDemand: "no",
		Clean:         "unknown",
		RoutedUSD:     new(0.5),
	}
	checkRow(t, scored(t, s)[0], want)
	s.Issues = []Issue{{"miss", "controls", "yes", "proof", true}}
	want.Issues, want.MaterialIssues, want.LeaveOneOutIssues = 1, 1, 1
	want.PooledRecall, want.MaterialRecall, want.LeaveOneOutRecall = new(0.0), new(0.0), new(0.0)
	checkRow(t, scored(t, s)[0], want)
	s.Reviews = nil
	scored(t, s)
}

func TestCleanControls(t *testing.T) {
	for _, tc := range []struct {
		summary, support, demand string
		want                     *bool
		precision                *float64
		demands, unknown         int
	}{
		{"no", "", "", new(true), nil, 0, 0},
		{"yes", "", "", new(false), nil, 1, 0},
		{"unknown", "", "", nil, nil, 0, 1},
		{"unknown", "no", "no", new(false), new(0.0), 0, 1},
		{"no", "unknown", "no", nil, nil, 0, 0},
		{"no", "unknown", "unknown", nil, nil, 0, 1},
		{"unknown", "unknown", "yes", new(false), nil, 1, 1},
		{"yes", "unknown", "unknown", new(false), nil, 1, 1},
	} {
		r := Review{
			ID:              "r",
			Profile:         "one",
			Axis:            "controls",
			SummaryDemand:   tc.summary,
			SummaryEvidence: "summary check",
		}
		if tc.support != "" {
			r.Findings = []Finding{{"1", "", tc.support, "unknown", "unknown", tc.demand, "check", ""}}
		}
		got := scored(t, Study{Clean: "yes", Reviews: []Review{r}})[0]
		if !reflect.DeepEqual(got.CleanRestraint, tc.want) || !reflect.DeepEqual(got.Precision, tc.precision) ||
			got.PooledRecall != nil || got.UnknownDemand != tc.unknown || got.Demands != tc.demands {
			t.Errorf("summary %s, support %s, demand %s: %+v", tc.summary, tc.support, tc.demand, got)
		}
	}
}

func TestAxes(t *testing.T) {
	for _, axis := range bench.Axes {
		s := Study{
			Clean:  "no",
			Issues: []Issue{{"i", axis, "no", "brief", true}},
			Reviews: []Review{
				{ID: "r", Profile: "example tuple", Axis: axis, SummaryDemand: "no", SummaryEvidence: "no request"},
			},
		}
		if got := scored(t, s)[0]; got.Issues != 1 || got.MaterialRecall != nil || got.CleanRestraint != nil {
			t.Errorf("unexpected %s row %+v", axis, got)
		}
	}
}

func TestInvalidStudy(t *testing.T) {
	for name, change := range map[string]func(*Study){
		"missing clean":          func(s *Study) { s.Clean = "" },
		"clean with known issue": func(s *Study) { s.Clean = "yes" },
		"blank issue ID":         func(s *Study) { s.Issues[0].ID = " " },
		"padded issue ID":        func(s *Study) { s.Issues[0].ID = " i" },
		"duplicate issue":        func(s *Study) { s.Issues = append(s.Issues, s.Issues[0]) },
		"issue axis":             func(s *Study) { s.Issues[0].Axis = "generalist" },
		"issue material":         func(s *Study) { s.Issues[0].Material = "" },
		"issue evidence":         func(s *Study) { s.Issues[0].Evidence = " \t" },
		"unbacked issue":         func(s *Study) { s.Issues[0].Historical = false },
		"review ID":              func(s *Study) { s.Reviews[1].ID = "r\x00" },
		"duplicate review":       func(s *Study) { s.Reviews[1].ID = "r" },
		"profile":                func(s *Study) { s.Reviews[1].Profile = " " },
		"duplicate assignment":   func(s *Study) { s.Reviews[1].Profile = "one" },
		"review axis":            func(s *Study) { s.Reviews[1].Axis = "generalist" },
		"summary":                func(s *Study) { s.Reviews[0].SummaryDemand = "No" },
		"summary evidence":       func(s *Study) { s.Reviews[0].SummaryEvidence = "" },
		"blank evidence": func(s *Study) {
			s.Reviews[1].SummaryDemand = "yes"
			s.Reviews[1].SummaryEvidence = " \t"
		},
		"wall":                   func(s *Study) { s.Reviews[1].WallMS = -1 },
		"cost":                   func(s *Study) { s.Reviews[1].RoutedUSD = new(-0.1) },
		"nan":                    func(s *Study) { s.Reviews[1].RoutedUSD = new(math.NaN()) },
		"infinite":               func(s *Study) { s.Reviews[1].RoutedUSD = new(math.Inf(1)) },
		"finding ID":             func(s *Study) { s.Reviews[1].Findings[0].ID = "" },
		"duplicate finding":      func(s *Study) { s.Reviews[1].Findings[1].ID = "1" },
		"finding evidence":       func(s *Study) { s.Reviews[1].Findings[1].Evidence = " \n" },
		"support":                func(s *Study) { s.Reviews[1].Findings[1].Supported = "" },
		"material":               func(s *Study) { s.Reviews[1].Findings[1].Material = "maybe" },
		"actionable":             func(s *Study) { s.Reviews[1].Findings[1].Actionable = "true" },
		"demand":                 func(s *Study) { s.Reviews[1].Findings[1].Demand = "" },
		"missing link":           func(s *Study) { s.Reviews[1].Findings[0].Issue = "" },
		"unknown issue":          func(s *Study) { s.Reviews[1].Findings[0].Issue = "other" },
		"material mismatch":      func(s *Study) { s.Reviews[1].Findings[0].Material = "unknown" },
		"unsupported nomination": func(s *Study) { s.Reviews[1].Findings[1].Issue = "i" },
		"unresolved nomination": func(s *Study) {
			s.Reviews[1].Findings[1].Supported = "unknown"
			s.Reviews[1].Findings[1].Issue = "i"
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := Study{
				Clean:  "no",
				Issues: []Issue{{"h", "controls", "no", "proof", true}, {"i", "controls", "yes", "proof", true}},
				Reviews: []Review{
					{ID: "r", Profile: "one", Axis: "controls", SummaryDemand: "no", SummaryEvidence: "no request"},
					{ID: "s", Profile: "two", Axis: "controls", SummaryDemand: "unknown", Findings: []Finding{
						{"1", "i", "yes", "yes", "yes", "no", "proof", ""},
						{"2", "", "no", "no", "no", "unknown", "refuted", ""},
					}},
				},
			}
			change(&s)
			if rows, err := Score(s); err == nil || rows != nil {
				t.Errorf("got %v, %v, want no rows and an error", rows, err)
			}
		})
	}
}
