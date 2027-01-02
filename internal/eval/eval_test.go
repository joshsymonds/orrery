package eval

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/campaign"
)

func load(path, dir string) (study, error) {
	return loadStudy(path, dir, false)
}

func fixture(t *testing.T) (string, string) {
	t.Helper()
	base := t.TempDir()
	data := filepath.Join(base, "cases")
	config := filepath.Join(base, "config")
	item := `{"ID":"d","Cluster":"a","Split":"development","Input":{"Kind":"discovery","Repo":"repo","Revision":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","Prompt":"brief","Specialists":{"performance":"check performance"}},"Gold":{"Notes":"secret","Runs":[{"ID":"h","Model":"reference","StartMS":1,"EndMS":2}],"Evidence":[{"ID":"e","Axis":"performance","Claim":"delay","Basis":"verified"}]}}`
	if err := os.WriteFile(data, []byte(item), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := `{"Host":"sandbox","Repos":{"repo":"/source"},"Corpus":["` + data + `"],"Trees":"` + base + `/trees","Split":"development","Parallel":2,"TimeoutSeconds":20,"Repeats":1,"MaxSteps":1,"Variants":[{"Agent":"eval-fixture","Model":"candidate","Harness":"muse","Effort":"high","Pipeline":"specialist-performance"}]}`
	if err := os.WriteFile(config, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	return config, filepath.Join(base, "out")
}

func TestOfflineCampaign(t *testing.T) {
	cfg, dir := fixture(t)
	execute := func(verb string, extra ...string) string {
		t.Helper()
		var buf bytes.Buffer
		if err := Command(
			t.Context(),
			append([]string{verb, "--config", cfg, "--dir", dir}, extra...),
			&buf,
			os.Getenv,
		); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	plan := execute("plan")
	if !strings.Contains(plan, "1 steps") || strings.Contains(plan, "secret") {
		t.Fatal(plan)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("preview created campaign state")
	}
	s, err := load(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.run.Execute(t.Context(), false, func(context.Context, campaign.Request) campaign.Worker {
		return campaign.Worker{
			Status: "complete",
			Response: bench.Response{
				Findings: []bench.Finding{{ID: "agent", Claim: "slow", Axis: "performance", Anchor: "f"}},
			},
		}
	}); err != nil {
		t.Fatal(err)
	}
	blind := execute("blind")
	for _, word := range []string{"secret", "reference", "candidate", "delay", "agent", "sandbox"} {
		if strings.Contains(blind, word) {
			t.Fatalf("exposed %s: %s", word, blind)
		}
	}
	var packet struct {
		ID       string
		Response bench.Response
	}
	if err = json.Unmarshal(
		[]byte(blind),
		&packet,
	); err != nil || packet.ID == "" ||
		packet.Response.Findings[0].ID != "r1" {
		t.Fatalf("%v %s", err, blind)
	}
	path := filepath.Join(t.TempDir(), "grades")
	grades := `{"` + packet.ID + `":{"Grades":{"Findings":{"r1":{"Manual":{"Outcome":"match","ID":"e"}}}}}}`
	if err = os.WriteFile(path, []byte(grades), 0600); err != nil {
		t.Fatal(err)
	}
	out := execute("compare", "--grades", path, "--history")
	for _, word := range []string{"reference", "candidate", "recall_performance"} {
		if !strings.Contains(out, word) {
			t.Fatalf("missing %s: %s", word, out)
		}
	}
	if strings.Contains(out, "secret") || strings.Contains(out, "delay") {
		t.Fatal("exposed private data")
	}
}

func TestNoAmbientDispatch(t *testing.T) {
	cfg, dir := fixture(t)
	for _, verb := range []string{"run", "resume", "compare", "judge", "unknown"} {
		var buf bytes.Buffer
		if err := Command(
			t.Context(),
			[]string{verb, "--config", cfg, "--dir", dir},
			&buf,
			func(string) string { t.Fatal("consulted ambient config"); return "" },
		); err == nil {
			t.Fatal(verb)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("created campaign on invalid config")
	}
}

func TestCompareObservedTokens(t *testing.T) {
	cfg, dir := fixture(t)
	s, err := load(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.run.Execute(t.Context(), false, func(context.Context, campaign.Request) campaign.Worker {
		return campaign.Worker{
			Status:           "timeout",
			Requests:         2,
			InputTokens:      300,
			CacheReadTokens:  90,
			CacheWriteTokens: 30,
			OutputTokens:     12,
		}
	}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = s.compare(t.Context(), &out, options{}); err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"ObservedTokens", "432 (1/1)"} {
		if !strings.Contains(out.String(), word) {
			t.Fatalf("missing %s: %s", word, out.String())
		}
	}
}

func TestGeneralistCampaignRetired(t *testing.T) {
	cfg, dir := fixture(t)
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(cfg, bytes.ReplaceAll(b, []byte("specialist-performance"), []byte("one")), 0600); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"plan", "run", "resume", "judge"} {
		var buf bytes.Buffer
		err = Command(t.Context(), []string{verb, "--config", cfg, "--dir", dir}, &buf, nil)
		if err == nil || !strings.Contains(err.Error(), "pipeline") || buf.Len() != 0 {
			t.Fatalf("%s allowed retired pipeline or failed late: %v", verb, err)
		}
	}
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("reserved an obsolete trial")
	}
}
