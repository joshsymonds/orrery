package main

import (
	"strings"
	"testing"
)

// defaultHostUnknownName is a name that no hosts file of these tests lists, and that is not the controller's one name.
const defaultHostUnknownName = "synthetic-nowhere"

// TestDefaultHostUnknownFailsStartup shows that controllerHost refuses a hosts file whose default names neither the
// controller's one name nor a listed host, and that it accepts a default that names one of those. The refusal names the
// default.
func TestDefaultHostUnknownFailsStartup(t *testing.T) {
	t.Run("unknown default", func(t *testing.T) {
		getenv, _ := hostMigrationEnv(t, "default = \""+defaultHostUnknownName+"\"\n")
		_, err := controllerHost(options{host: hostMigrationName}, getenv)
		if err == nil {
			t.Fatalf("controllerHost accepted a default naming no host")
		}
		if !strings.Contains(err.Error(), defaultHostUnknownName) {
			t.Errorf("controllerHost error %q does not name the default", err)
		}
	})
	t.Run("the controller's host", func(t *testing.T) {
		getenv, _ := hostMigrationEnv(t, "default = \""+hostMigrationName+"\"\n")
		name, err := controllerHost(options{host: hostMigrationName}, getenv)
		if err != nil {
			t.Fatalf("controllerHost with the default the controller's host: %v", err)
		}
		if name != hostMigrationName {
			t.Errorf("controllerHost = %q, want %q", name, hostMigrationName)
		}
	})
	t.Run("the controller name", func(t *testing.T) {
		getenv, _ := hostMigrationEnv(t,
			"name = \""+hostMigrationFileName+"\"\ndefault = \""+hostMigrationFileName+"\"\n")
		name, err := controllerHost(options{host: hostMigrationName}, getenv)
		if err != nil {
			t.Fatalf("controllerHost with the default the one name: %v", err)
		}
		if name != hostMigrationFileName {
			t.Errorf("controllerHost = %q, want %q", name, hostMigrationFileName)
		}
	})
	t.Run("a listed host", func(t *testing.T) {
		getenv, _ := hostMigrationEnv(t,
			"default = \""+fleetSecretAgentName+"\"\n"+fleetSecretHostsFile("synthetic-agent.example:7443"))
		opts := options{host: hostMigrationName, fleetSecret: fleetSecretFileWith(t, fleetSecretText)}
		if _, err := controllerHost(opts, getenv); err != nil {
			t.Fatalf("controllerHost with the default a listed host: %v", err)
		}
	})
}
