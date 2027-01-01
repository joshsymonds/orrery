package eval

import (
	"os"
	"path/filepath"
	"testing"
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
