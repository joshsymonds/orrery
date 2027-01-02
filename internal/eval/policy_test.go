package eval

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/campaign"
)

func TestControllerPolicy(t *testing.T) {
	path, dir := fixture(t)
	s, err := load(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	s.cfg.ControllerConfig = root
	if err = os.Mkdir(filepath.Join(root, "vada"), 0700); err != nil {
		t.Fatal(err)
	}
	put := func(file, body string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(root, "vada", file), []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	role := "[eval-fixture]\nharness='muse'\nmodel='candidate'\neffort='high'\n"
	put("role-definitions.toml", role)
	put("hosts.toml", "name='sandbox'\n")
	if _, err = s.cfg.policy(); err == nil {
		t.Fatal("permitted local worker")
	}
	put("hosts.toml", "name='private'\n[[hosts]]\nname='sandbox'\naddress='node.test:8100'\n")
	key, err := s.cfg.policy()
	if err != nil {
		t.Fatal(err)
	}
	put("role-definitions.toml", role+"prompt='changed'\n")
	changed, err := s.cfg.policy()
	if err != nil || key == changed {
		t.Fatalf("changed instructions accepted: %s %v", key, err)
	}
}

func TestDaybreakPolicyAndResume(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "vada"), 0700); err != nil {
		t.Fatal(err)
	}
	put := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const hosts = "name='private'\n[[hosts]]\nname='sandbox'\naddress='node.test:8100'\n"
	put("vada/hosts.toml", hosts)
	put("vada/role-definitions.toml", "[eval-sol]\nharness='codex'\nmodel='gpt-6-sol'\neffort='high'\n")
	put(
		"cases",
		`{"ID":"d","Cluster":"a","Split":"development","Input":{"Kind":"discovery","Repo":"repo",`+
			`"Revision":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","Prompt":"brief",`+
			`"Specialists":{"controls":"Check only the specified guarantee."}},`+
			`"Gold":{"Runs":[{"ID":"h","Model":"reference","StartMS":1,"EndMS":2}]}}`,
	)
	config := `{
		"ControllerConfig":"` + root + `", "Host":"sandbox","Repos":{"repo":"/source"},"Corpus":["` + root + `/cases"],
		"Split":"development","Parallel":1,"TimeoutSeconds":20,"Repeats":1,"MaxSteps":1,
		"Variants":[{"Agent":"","Model":"gpt-6-sol+daybreak","Harness":"codex",
		             "Effort":"high","Pipeline":"specialist-controls"}]
	}`
	read := func(data string) study {
		t.Helper()
		put("config", data)
		s, err := load(filepath.Join(root, "config"), filepath.Join(root, "out"))
		if err != nil {
			t.Fatal(err)
		}
		s.run.Policy, err = s.cfg.policy()
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := read(config)
	const reason = "Daybreak access refused"
	if err := s.run.Execute(t.Context(), false, func(context.Context, campaign.Request) campaign.Worker {
		return campaign.Worker{Status: infrastructure, End: "failed", Reason: reason}
	}); err != nil {
		t.Fatal(err)
	}
	never := func(context.Context, campaign.Request) campaign.Worker {
		t.Fatal("dispatched again")
		return campaign.Worker{}
	}
	if err := read(config).run.Execute(t.Context(), true, never); err != nil {
		t.Fatal(err)
	}
	rec, err := s.run.Read(0)
	if err != nil || rec.Trial.Route != s.run.Plans[0].Trial.Route || rec.Workers[0].Reason != reason {
		t.Fatalf("record %+v, error %v", rec, err)
	}
	if err = read(strings.Replace(config, "high", "low", 1)).run.Execute(t.Context(), true, never); err == nil {
		t.Fatal("resumed changed effort")
	}
	put("vada/routing.toml", "[models]\n'chatgpt/alias'='gpt-6-sol+daybreak'\n")
	if err = read(config).run.Execute(t.Context(), true, never); err == nil {
		t.Fatal("resumed changed policy")
	}
	v := s.cfg.Variants[0]
	v.Agent, v.Model = "eval-sol", "gpt-6-sol"
	s.cfg.Variants = append(s.cfg.Variants, v)
	if _, err = s.cfg.policy(); err != nil {
		t.Fatal(err)
	}
	put("vada/role-definitions.toml", "[eval-sol]\nharness='codex'\nmodel='chatgpt/alias'\neffort='high'\n")
	if _, err = s.cfg.policy(); err == nil {
		t.Fatal("ignored named role drift")
	}
	put("vada/role-definitions.toml", "[eval-sol]\nharness='codex'\nmodel='gpt-6-sol+daybreak'\neffort='high'\n")
	put("vada/routing.toml", "[models]\n'gpt-6-sol+daybreak'='gpt-6-sol'\n")
	if _, err = s.cfg.policy(); err == nil {
		t.Fatal("accepted named Daybreak rewritten as plain Sol")
	}
	s.cfg.Variants = s.cfg.Variants[:1]
	if _, err = s.cfg.policy(); err != nil {
		t.Fatalf("routing overrode explicit selection: %v", err)
	}
	put("vada/hosts.toml", "name='sandbox'\n")
	if _, err = s.cfg.policy(); err == nil {
		t.Fatal("accepted local worker")
	}
}
