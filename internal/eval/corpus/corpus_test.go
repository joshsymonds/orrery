package corpus_test

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/corpus"
)

const revision = "0123456789abcdef0123456789abcdef01234567"

func discovery() bench.Case {
	return bench.Case{
		ID: "example-review", Cluster: "example-design", Split: "development",
		Input: bench.Input{Kind: "discovery", Repo: "example-repo", Revision: revision, Prompt: "Review."},
		Gold: bench.Gold{Runs: []bench.Record{
			{ID: "a", Model: "example-high", Status: "done", StartMS: 6, EndMS: 22, ListUSD: new(2.0)},
			{
				ID:        "b",
				Model:     "example-high",
				Status:    "done",
				StartMS:   1,
				EndMS:     15,
				ListUSD:   new(3.0),
				RoutedUSD: new(1.0),
			},
		}},
	}
}

func engineering() bench.Case {
	return bench.Case{
		ID: "example-brief", Cluster: "example-design", Split: "development",
		Input: bench.Input{Kind: "engineering", Repo: "example-repo", Revision: revision, Prompt: "Implement."},
		Gold:  bench.Gold{Oracle: &bench.Oracle{Patch: "hidden test", Check: []string{"example-check"}}},
	}
}

func line(t *testing.T, c bench.Case) string {
	t.Helper()
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func read(t *testing.T, inputs ...string) corpus.Data {
	t.Helper()
	readers := make([]io.Reader, 0, len(inputs))
	for _, input := range inputs {
		readers = append(readers, strings.NewReader(input))
	}
	data, err := corpus.Read(readers...)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRead(t *testing.T) {
	brief, review := engineering(), discovery()
	review.Input.Specialists = map[string]string{"controls": strings.Repeat("x", 128<<10)}
	review.Gold.Evidence = []bench.Finding{{ID: "example-finding", Claim: "hidden claim"}}
	data := read(t, line(t, brief), line(t, review))
	if !reflect.DeepEqual(data.Cases, []bench.Case{brief, review}) {
		t.Error("cases changed in transit")
	}
	want := bench.Trial{
		CaseID: review.ID, Cluster: review.Cluster, Split: review.Split, Kind: review.Input.Kind,
		Model: "example-high", Harness: "recorded", Route: "historical", Pipeline: "five",
		Repeat: 1, Status: "ungraded", WallMS: 21, ListUSD: new(5.0),
	}
	if !reflect.DeepEqual(data.History, []bench.Trial{want}) {
		t.Fatalf("got history %+v, want only the recorded Discovery trial", data.History)
	}
}

func TestDigest(t *testing.T) {
	a, b := line(t, discovery()), line(t, engineering())
	digest := read(t, a, b).Digest
	if decoded, err := hex.DecodeString(digest); err != nil || len(decoded) != 32 {
		t.Fatalf("expected SHA-256 digest, got %q", digest)
	}
	if read(t, a+"\r\n"+b+"\n").Digest != digest {
		t.Fatal("file boundaries or line endings changed digest")
	}
	for name, input := range map[string]string{
		"order":         b + "\n" + a,
		"omitted brief": a,
		"identity":      a + "\n" + strings.Replace(b, "example-brief", "example-other", 1),
		"prompt":        a + "\n" + strings.Replace(b, "Implement.", "Fix.", 1),
		"oracle":        a + "\n" + strings.Replace(b, "hidden test", "new test", 1),
		"run":           strings.Replace(a, "22", "24", 1) + "\n" + b,
	} {
		if read(t, input).Digest == digest {
			t.Errorf("%s did not affect digest", name)
		}
	}
}

func TestHistory(t *testing.T) {
	c := discovery()
	first, last := &c.Gold.Runs[0], &c.Gold.Runs[1]
	first.Model = "example-low"
	first.ListUSD = nil
	first.RoutedUSD = new(0.0)
	first.Status = "blocked"
	trial := read(t, line(t, c)).History[0]
	if trial.Model != "mixed" || trial.ListUSD != nil || trial.RoutedUSD == nil || *trial.RoutedUSD != 1 ||
		trial.Status != "blocked" {
		t.Fatalf("unexpected mixed history %+v", trial)
	}
	for _, status := range []string{"missing", ""} {
		first.Status, last.Status = status, "blocked"
		if read(t, line(t, c)).History[0].Status != "unavailable" {
			t.Error("blocked run masked missing history")
		}
	}
}

func TestEngineeringCohorts(t *testing.T) {
	c := engineering()
	c.Gold.Runs = []bench.Record{{
		ID: "example-run", Model: "example-high", Status: "ready", StartMS: 1, EndMS: 1,
		Revision: strings.Repeat("a", 40),
	}}
	for _, cohort := range []string{"commission", "initial-correction", "subsequent-correction", "other"} {
		c.Gold.Notes = `{"cohort":"` + cohort + `","more":true}`
		want := cohort
		if cohort == "other" {
			want = "engineering"
		}
		if got := read(t, line(t, c)).History[0].Pipeline; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func reject(t *testing.T, readers ...io.Reader) {
	t.Helper()
	data, err := corpus.Read(readers...)
	if err == nil || strings.Contains(err.Error(), "private") || !reflect.DeepEqual(data, corpus.Data{}) {
		t.Fatalf("expected redacted error and no partial data, got %v and %d cases", err, len(data.Cases))
	}
}

func TestInvalidInput(t *testing.T) {
	reject(t)
	reject(t, nil)
	reject(t, iotest.ErrReader(errors.New("private reader failure")))
	good := line(t, engineering())
	for _, bad := range []string{
		"", "\n", "null", "private", good + " {}", good + "\n\n",
		`{"private":true,` + good[1:],
		`{"ID":"private",` + good[1:],
		strings.Replace(good, `"ID"`, `"id"`, 1),
	} {
		reject(t, strings.NewReader(line(t, discovery())), strings.NewReader(bad))
	}
	_, err := corpus.Read(strings.NewReader(good), strings.NewReader(line(t, discovery())+"\nprivate"))
	if err == nil || !strings.Contains(err.Error(), "input 2 line 2") || strings.Contains(err.Error(), "private") {
		t.Fatalf("missing safe location: %v", err)
	}
}

func TestInvalidCase(t *testing.T) {
	for name, change := range map[string]func(*bench.Case){
		"id":                   func(c *bench.Case) { c.ID = " " },
		"cluster":              func(c *bench.Case) { c.Cluster += " " },
		"split":                func(c *bench.Case) { c.Split = "private" },
		"kind":                 func(c *bench.Case) { c.Input.Kind = "private" },
		"repo":                 func(c *bench.Case) { c.Input.Repo = "" },
		"short revision":       func(c *bench.Case) { c.Input.Revision = "abcd" },
		"invalid revision":     func(c *bench.Case) { c.Input.Revision = strings.Repeat("g", 40) },
		"prompt":               func(c *bench.Case) { c.Input.Prompt = "\t " },
		"no discovery history": func(c *bench.Case) { c.Gold.Runs = nil },
		"run id":               func(c *bench.Case) { c.Gold.Runs[0].ID = "" },
		"repeated run":         func(c *bench.Case) { c.Gold.Runs[0].ID = "b" },
		"model":                func(c *bench.Case) { c.Gold.Runs[0].Model = "\t" },
		"start":                func(c *bench.Case) { c.Gold.Runs[0].StartMS = 0 },
		"end":                  func(c *bench.Case) { c.Gold.Runs[0].EndMS = 5 },
		"tokens":               func(c *bench.Case) { c.Gold.Runs[0].Tokens = -1 },
		"record revision":      func(c *bench.Case) { c.Gold.Runs[0].Revision = "private" },
		"list":                 func(c *bench.Case) { c.Gold.Runs[0].ListUSD = new(-1.0) },
		"routed":               func(c *bench.Case) { c.Gold.Runs[0].RoutedUSD = new(-1.0) },
	} {
		t.Run(name, func(t *testing.T) {
			c := discovery()
			change(&c)
			reject(t, strings.NewReader(line(t, c)))
		})
	}
}

func TestCorpusWideIdentity(t *testing.T) {
	first, next := discovery(), engineering()
	reject(t, strings.NewReader(line(t, next)+"\n"+line(t, next)))
	next.Split = "holdout"
	reject(t, strings.NewReader(line(t, first)), strings.NewReader(line(t, next)))
	next.Cluster = "example-other"
	read(t, line(t, first), line(t, next))
	next.Gold.Runs = first.Gold.Runs[:1]
	reject(t, strings.NewReader(line(t, first)), strings.NewReader(line(t, next)))
}
