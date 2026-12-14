package main

import (
	"path/filepath"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// Attach only to sessions.sock, after the relay took its own configuration.
func installFleetProof(cfg *enginehost.ServeConfig, st *store.Store, getenv func(string) string) {
	if st == nil {
		return
	}
	dir, err := stateDirOf(getenv)
	if err != nil {
		return
	}
	enginehost.InstallFleetProof(cfg, filepath.Join(dir, "fleet-proof"))
}
