package providercli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/vada/internal/exectest"
	"github.com/joshsymonds/vada/internal/roles"
)

func queryProvider(t *testing.T, script string) Provider {
	t.Helper()
	state := t.TempDir()
	if err := os.Mkdir(filepath.Join(state, "agy-home"), 0700); err != nil {
		t.Fatal(err)
	}
	exectest.WriteFile(t, filepath.Join(state, "agy"), []byte("#!/bin/sh\n"+script), 0700)
	t.Setenv("PATH", state+":"+os.Getenv("PATH"))
	p, err := Resolve(state, roles.HarnessAntigravity)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestModelsInheritedPipes(t *testing.T) {
	for _, tc := range []struct {
		name, helper string
		want         []Model
	}{
		{"stderr", "sleep 2 >/dev/null &", []Model{{"one", "First"}}},
		{"stdout", `(sleep 2; printf 'two\tSecond\n') &`, []Model{{"one", "First"}, {"two", "Second"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := queryProvider(t, `[ "$*" = models ] || exit 1
printf 'one\tFirst\n'
`+tc.helper)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			got, err := p.Models(ctx)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("Models = %v, %v, want %v", got, err, tc.want)
			}
		})
	}
}

func TestQuotaInheritedStderr(t *testing.T) {
	p := queryProvider(t, `[ "$*" = "-p /usage --output-format json" ] || exit 1
echo '{"command":{"name":"usage","data":{"groups":[{"name":"Gemini","buckets":[{"window":"5h","remaining_fraction":0.75}]}]}}}'
sleep 2 >/dev/null &`)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	q, err := p.Quota(ctx)
	if err != nil || q.Unavailable || len(q.Windows) != 1 || q.Windows[0].GetUsed() != 0.25 {
		t.Fatalf("Quota = %v, %v", q, err)
	}
}

func TestModelsLimits(t *testing.T) {
	for _, tc := range []struct {
		script string
		want   int
	}{
		{"yes x | head -n 16384", 16384},
		{"yes x | head -n 16385", 0},
		{"printf x; head -c 4194303 /dev/zero | tr '\\000' ' '", 1},
		{"printf x; head -c 4194304 /dev/zero | tr '\\000' ' '", 0},
	} {
		p := queryProvider(t, tc.script)
		models, err := p.Models(t.Context())
		if len(models) != tc.want || (err != nil) != (tc.want == 0) {
			t.Errorf("%s: got %d models, %v, want %d", tc.script, len(models), err, tc.want)
		}
	}
}

func TestModelsStopsHelpers(t *testing.T) {
	p := queryProvider(t, `printf 'one\n'
sleep 30 &
printf %s "$!" > "$HOME/helper"
wait`)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if models, err := p.Models(ctx); err == nil || models != nil {
		t.Fatal("accepted canceled listing")
	}
	raw, err := os.ReadFile(filepath.Join(p.Home, "helper"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(raw))
	if err != nil || pid <= 0 {
		t.Fatalf("helper pid %q: %v", raw, err)
	}
	if !exectest.KilledOrGone(t, pid) {
		t.Errorf("helper %d survived cancellation", pid)
		if err = syscall.Kill(pid, syscall.SIGKILL); err != nil {
			t.Error(err)
		}
	}
}
