package eval

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPooledOffline(t *testing.T) {
	t.Parallel()
	const study = `{"Issues":[],"Reviews":[{"ID":"r","Profile":"p","Axis":"rigidity","SummaryDemand":"no","SummaryEvidence":"read summary","WallMS":0,"RoutedUSD":null,"Findings":[]}],"Clean":"yes"}`
	path := filepath.Join(t.TempDir(), "study.json")
	var buf bytes.Buffer
	args := []string{"pooled", "--input", path}
	run := func(s string, extra ...string) error {
		buf.Reset()
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		return Command(
			t.Context(),
			append(args, extra...),
			&buf,
			func(string) string { t.Fatal("unexpected credential read"); return "" },
		)
	}
	if err := run(
		strings.Replace(study, `"WallMS":0`, `"WallMS":19`, 1),
	); err != nil ||
		!bytes.Contains(buf.Bytes(), []byte(`"WallMS":19`)) {
		t.Fatalf("missing measurement: %v, %s", err, buf.String())
	}
	for _, bad := range []string{
		"", study + study,
		strings.Replace(study, `"WallMS":0,`, "", 1),
		strings.Replace(study, `"WallMS":0`, `"WallMS":null`, 1),
		strings.Replace(study, `,"Findings":[]`, "", 1),
		strings.Replace(study, `"Findings":[]`, `"Findings":null`, 1),
		strings.Replace(study, `"Issues":[],`, "", 1),
		`{"Issues":[],"Clean":"yes"}`,
		`{"Issues":[],"Reviews":[],"Clean":"yes","EvidenceConcern":"held"}`, `{"Reviews":[{"ID":"x","Profile":"p","Axis":"five","SummaryDemand":"yes"}],"Clean":"no"}`,
	} {
		if err := run(bad); err == nil || buf.Len() != 0 {
			t.Errorf("accepted invalid input %s", bad)
		}
	}
	if err := run(study, "--live"); err == nil || buf.Len() != 0 {
		t.Fatal("accepted live option")
	}
	if err := run(study); err != nil {
		t.Fatal(err)
	}
	var rows []struct{ ID string }
	if err := json.Unmarshal(buf.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].ID != "r" {
		t.Fatalf("unexpected report %s (%v)", buf.String(), err)
	}
}

func TestPairedControlsCommand(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "controls")
	var out bytes.Buffer
	if err := Command(t.Context(), []string{"scenarios", "--paired", "--dir", dir}, &out, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "plan.json")); !os.IsNotExist(err) {
		t.Fatal("unexpected combined plan")
	}
	for _, axis := range []string{"rigidity", "conformance", "performance", "parsimony"} {
		cfg := filepath.Join(dir, "plan-"+axis+".json")
		if err := Command(t.Context(), []string{"plan", "--config", cfg}, &out, nil); err != nil {
			t.Fatal(err)
		}
	}
}
