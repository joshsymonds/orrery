package calibration

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/score"
)

func observation(id, split string, label bool, probability float64) Row {
	return Row{ID: id, Cluster: id, Split: split, Model: "example/a-1", Criterion: "rigidity", Version: "v1",
		Label: &label, Probability: &probability, USD: new(0.125)}
}

func sample(split string) []Row {
	rows := make([]Row, 0, 40)
	for i := range 20 {
		rows = append(rows,
			observation(fmt.Sprintf("%s-p%02d", split, i), split, true, .8),
			observation(fmt.Sprintf("%s-n%02d", split, i), split, false, .2))
	}
	return rows
}

func runRows(t *testing.T, rows []Row) []byte {
	t.Helper()
	var input, out bytes.Buffer
	for _, row := range rows {
		b, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		input.Write(b)
		input.WriteByte('\n')
	}
	if err := Run(&input, &out); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// Check the JSON contract independently of the implementation.
type counts struct {
	Rows, Clusters, ActualYes, ActualNo, AbstainedYes, AbstainedNo int
	Yes, No                                                        struct {
		Decisions, Wrong, Clusters, WrongClusters int
		WrongIDs                                  []string
		ErrorRate                                 *float64
	}
	Unknown struct {
		YesIDs, NoIDs []string
		Abstained     int
	}
	Coverage, KnownUSD    *float64
	MissingUSD            int
	MissingProbabilityIDs []string
}

type result struct {
	Groups []struct {
		Model, Criterion, Version, Validation string
		Thresholds                            *score.Thresholds
		Calibration, Holdout                  counts
		Diagnostics                           []string
	}
	Comparisons []struct {
		ModelA, ModelB, Criterion, Version string
		Calibration, Holdout               struct {
			OnlyA, OnlyB []string
			Shared       int
		}
		MatchedA, MatchedB counts
		DisagreementIDs    []string
	}
}

func analyze(t *testing.T, rows []Row) result {
	t.Helper()
	var got result
	if err := json.Unmarshal(runRows(t, rows), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Groups) == 0 {
		t.Fatal("missing groups")
	}
	return got
}

func TestFrozenHoldout(t *testing.T) {
	rows := sample("calibration")
	unknown := observation("unknown", "holdout", true, 1)
	unknown.Label = nil
	missing := observation("missing", "holdout", true, 1)
	missing.Probability, missing.USD = nil, nil
	rows = append(rows,
		observation("wrong-yes", "holdout", false, .8),
		observation("wrong-no", "holdout", true, .2),
		observation("right-yes", "holdout", true, .99),
		observation("right-no", "holdout", false, .01),
		observation("another-no", "holdout", false, 0),
		observation("middle", "holdout", false, .5),
		unknown, missing,
		observation("ignore", "development", false, 1))
	g := analyze(t, rows).Groups[0]
	if g.Thresholds == nil || *g.Thresholds != (score.Thresholds{Reject: .2, Accept: .8}) ||
		g.Validation != "over_budget" {
		t.Fatalf("holdout or development changed fit, or missed errors: %+v", g)
	}
	h := g.Holdout
	if h.Rows != 8 || h.Clusters != 8 || h.ActualYes != 3 || h.ActualNo != 4 ||
		h.AbstainedYes != 1 || h.AbstainedNo != 1 ||
		h.Coverage == nil || *h.Coverage != 5.0/7 ||
		!slices.Equal(h.MissingProbabilityIDs, []string{"missing"}) {
		t.Fatalf("wrong denominators: %+v", h)
	}
	if h.Yes.Decisions != 2 || h.Yes.Wrong != 1 || h.Yes.ErrorRate == nil || *h.Yes.ErrorRate != .5 ||
		!slices.Equal(h.Yes.WrongIDs, []string{"wrong-yes"}) ||
		h.No.Decisions != 3 || h.No.Wrong != 1 || h.No.ErrorRate == nil || *h.No.ErrorRate != 1.0/3 ||
		!slices.Equal(h.No.WrongIDs, []string{"wrong-no"}) {
		t.Fatalf("wrong confusion counts: %+v", h)
	}
	if !slices.Equal(h.Unknown.YesIDs, []string{"unknown"}) || h.KnownUSD == nil || *h.KnownUSD != .875 ||
		h.MissingUSD != 1 {
		t.Fatalf("unknowns or cost lost: %+v", h)
	}
}

func TestBudgetAndEvidence(t *testing.T) {
	rows := sample("calibration")
	// Accepting the next two tied scores would exceed the budget. One error
	// among 20 is allowed. The next correct score adds coverage.
	rows[0].Label = new(false)
	rows = append(rows, observation("add", "calibration", true, .71),
		observation("stop", "calibration", false, .7), observation("tie", "calibration", true, .7))
	rows = append(rows, sample("holdout")...)
	g := analyze(t, rows).Groups[0]
	if g.Thresholds == nil || g.Thresholds.Accept != .71 || g.Calibration.Yes.Decisions != 21 ||
		g.Calibration.Yes.WrongClusters != 1 || g.Validation != "within_budget" {
		t.Fatalf("coverage or budget: %+v", g)
	}
	for _, mode := range []string{"repeats", "unresolved", "missing", "too few", "all yes", "noisy"} {
		sparse := sample("calibration")
		switch mode {
		case "repeats":
			for i := range sparse {
				sparse[i].Cluster = "family"
			}
		case "unresolved":
			sparse[0].Label = nil
		case "missing":
			sparse[0].Probability = nil
		case "too few":
			sparse = sparse[1:]
		case "all yes":
			for i := range sparse {
				sparse[i].Probability = new(1.0)
			}
		case "noisy":
			sparse[0].Label, sparse[2].Label = new(false), new(false)
		}
		group := analyze(t, append(sparse, sample("holdout")...)).Groups[0]
		if group.Thresholds != nil || group.Validation != "manual" || group.Holdout.Yes.Decisions != 0 ||
			group.Holdout.No.Decisions != 0 || len(group.Diagnostics) == 0 {
			t.Errorf("%s: expected manual, got %+v", mode, group)
		}
	}
}

func TestPinnedGroupsAndMatchedCases(t *testing.T) {
	rows := sample("calibration")
	second := sample("calibration")
	for i := range second {
		second[i].Model = "example/b-1"
	}
	x := observation("x", "holdout", true, 1)
	y := observation("y", "holdout", false, 0)
	z := observation("z", "holdout", false, 0)
	z.Model = second[0].Model
	other := x
	other.Model = z.Model
	other.Probability = new(.1)
	version, criterion := x, x
	version.Version = "v2"
	criterion.Criterion = "support"
	rows = append(rows, second...)
	rows = append(rows, x, y, z, other, version, criterion, observation("extra", "calibration", true, .8))
	got := analyze(t, rows)
	if len(got.Groups) != 4 || len(got.Comparisons) != 1 {
		t.Fatalf("mixed groups: %+v", got)
	}
	for _, g := range got.Groups {
		if (g.Version != "v1" || g.Criterion != "rigidity") && (g.Thresholds != nil || g.Validation != "manual") {
			t.Errorf("borrowed calibration: %+v", g)
		}
		if g.Model == x.Model && g.Version == "v1" && g.Criterion == "rigidity" && g.Validation != "insufficient" {
			t.Errorf("trusted tiny holdout: %+v", g)
		}
	}
	p := got.Comparisons[0]
	if p.ModelA != x.Model || p.ModelB != z.Model || p.Criterion != "rigidity" || p.Version != "v1" ||
		p.Calibration.Shared != 40 || !slices.Equal(p.Calibration.OnlyA, []string{"extra"}) ||
		p.Holdout.Shared != 1 || !slices.Equal(p.Holdout.OnlyA, []string{"y"}) ||
		!slices.Equal(p.Holdout.OnlyB, []string{"z"}) ||
		p.MatchedA.Rows != 1 || p.MatchedA.Yes.Decisions != 1 || p.MatchedB.No.Wrong != 1 ||
		!slices.Equal(p.DisagreementIDs, []string{"x"}) {
		t.Errorf("unmatched or misaligned comparison: %+v", p)
	}
	first := runRows(t, rows)
	slices.Reverse(rows)
	if !bytes.Equal(first, runRows(t, rows)) {
		t.Error("report depends on input order")
	}
}

func TestClusterAndDecisionBudgets(t *testing.T) {
	for _, concentrated := range []bool{false, true} {
		rows := sample("calibration")
		// Two bad families among 20, diluted by correct repeats, or two
		// errors on the same family among 21 decisions.
		rows[1].Label = new(true)
		if concentrated {
			bad := observation("repeat", "calibration", true, .2)
			bad.Cluster = rows[1].Cluster
			rows = append(rows, bad)
		} else {
			rows[3].Label = new(true)
			for i := range 20 {
				good := observation(fmt.Sprintf("extra-%d", i), "calibration", false, .2)
				good.Cluster = rows[5].Cluster
				rows = append(rows, good)
			}
		}
		g := analyze(t, rows).Groups[0]
		if g.Validation != "manual" || g.Thresholds != nil {
			t.Fatalf("concentrated=%t: missed error budget: %+v", concentrated, g)
		}
	}
}

func TestUnresolvedAndMissing(t *testing.T) {
	rows := sample("calibration")
	for _, r := range []Row{
		observation("no", "holdout", false, .2),
		observation("none", "holdout", false, .5),
		observation("uncertain", "calibration", true, .7),
	} {
		r.Label, r.USD = nil, nil
		rows = append(rows, r)
	}
	g := analyze(t, rows).Groups[0]
	h := g.Holdout
	if g.Thresholds == nil || g.Thresholds.Accept != .8 || g.Validation != "insufficient" ||
		h.KnownUSD != nil || h.MissingUSD != 2 || h.Coverage != nil || h.Yes.ErrorRate != nil || h.No.ErrorRate != nil ||
		!slices.Equal(h.Unknown.NoIDs, []string{"no"}) || h.Unknown.Abstained != 1 {
		t.Fatalf("unresolved changed thresholds, money or denominators: %+v", g)
	}
}

func TestSyntheticFixture(t *testing.T) {
	in, err := os.Open("testdata/synthetic.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	var out bytes.Buffer
	if err = Run(in, &out); err != nil {
		t.Fatal(err)
	}
	var got report
	if err = json.Unmarshal(out.Bytes(), &got, json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	if got.Policy.MinClustersPerDecision != 20 || got.Policy.MaxFalseAcceptRate != .05 ||
		got.Policy.MaxFalseRejectRate != .05 || got.Policy.GridStep != .01 {
		t.Errorf("wrong policy: %+v", got.Policy)
	}
	if len(got.Groups) != 2 || len(got.Comparisons) != 1 || got.Comparisons[0].Holdout.Shared != 1 ||
		!slices.Equal(got.Comparisons[0].Holdout.OnlyA, []string{"missing-contract"}) {
		t.Fatalf("example changed: %s", &out)
	}
	for _, g := range got.Groups {
		if g.Thresholds != nil || g.Validation != "manual" || g.Holdout.AbstainedYes != 1 {
			t.Errorf("tiny fixture must stay manual: %+v", g)
		}
	}
}
