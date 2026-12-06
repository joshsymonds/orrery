package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/server"
)

// oneNameServeHostsName is the top-level name the hosts file of TestControllerOneNameServeListing gives the controller. It
// differs from the machine's host name, which the listing names when the file sets no name.
const oneNameServeHostsName = "synthetic-desk"

// oneNameServeEnv returns the getenv of a serve that reads a hosts file holding contents under its config directory,
// which the test owns.
func oneNameServeEnv(t *testing.T, contents string) func(string) string {
	t.Helper()
	config := t.TempDir()
	dir := filepath.Join(config, "orrery")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("make hosts directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hosts.toml"), []byte(contents), 0o600); err != nil {
		t.Fatalf("write hosts file: %v", err)
	}
	env := map[string]string{"XDG_CONFIG_HOME": config}
	return func(key string) string { return env[key] }
}

// TestControllerOneNameServeListing shows that serve's pane listing names the controller by the one name orreryd gives
// it: the hosts file's top-level name when the file sets one, and the machine's host name when it sets none.
func TestControllerOneNameServeListing(t *testing.T) {
	t.Run("the hosts file's name", func(t *testing.T) {
		getenv := oneNameServeEnv(t, "name = \""+oneNameServeHostsName+"\"\n")
		var cfg server.Config
		if err := setServeHosts(&cfg, getenv, ""); err != nil {
			t.Fatalf("setServeHosts: %v", err)
		}
		if cfg.HostName != oneNameServeHostsName {
			t.Errorf("serve's listing names the controller %q, want the hosts file's name %q",
				cfg.HostName, oneNameServeHostsName)
		}
	})
	t.Run("no name in the file", func(t *testing.T) {
		getenv := oneNameServeEnv(t, "")
		machine, err := os.Hostname()
		if err != nil {
			t.Fatalf("read the machine's host name: %v", err)
		}
		var cfg server.Config
		if err := setServeHosts(&cfg, getenv, ""); err != nil {
			t.Fatalf("setServeHosts: %v", err)
		}
		if cfg.HostName != machine {
			t.Errorf("serve's listing names the controller %q, want the machine's host name %q", cfg.HostName, machine)
		}
	})
}
