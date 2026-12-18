package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/childproc"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
	"github.com/joshsymonds/orrery/internal/journeys/sandbox"
)

func selectCases(proof string, explicit bool) ([]journeys.Scenario, error) {
	all := []journeys.Scenario{session("claude"), session("codex")}
	var names []string
	if explicit {
		names = []string{proof}
		if proof == "runtime" {
			names = []string{"runtime-claude", "runtime-codex"}
		}
	}
	return registry.Select(all, names)
}

type runner struct {
	revision string
	cfg      sandbox.Config
}

func prepare(t *testing.T) runner {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	revision, err := exec.CommandContext(t.Context(), "git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("identify tested revision: %v", err)
	}
	bin := t.TempDir()
	build := exec.CommandContext(
		t.Context(),
		"go",
		"build",
		"-o",
		bin+"/",
		"../../../cmd/orrery",
		"../../../cmd/orreryd",
	)
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := childproc.Run(build); err != nil {
		t.Fatalf("build journey binaries: %v", err)
	}
	return runner{revision: strings.TrimSpace(string(revision)), cfg: sandbox.Config{
		Runner: exe, CLI: filepath.Join(bin, "orrery"), Daemon: filepath.Join(bin, "orreryd"),
		Tools: os.Getenv("ORRERY_JOURNEY_TOOLS"), Closure: os.Getenv("ORRERY_JOURNEY_CLOSURE"),
	}}
}

func (r runner) run(ctx context.Context, name string) (journeys.Result, error) {
	var res journeys.Result
	cfg := r.cfg
	cfg.Args = []string{"world", name, r.revision}
	cmd, err := sandbox.Command(ctx, cfg)
	if err != nil {
		return res, err
	}
	var data bytes.Buffer
	cmd.Stdout = &data
	if err := childproc.Run(cmd); err != nil {
		return res, fmt.Errorf("world failed: %w", err)
	}
	if err := json.Unmarshal(data.Bytes(), &res); err != nil {
		return res, errors.New("missing or invalid journey report")
	}
	return res, nil
}
