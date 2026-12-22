package released

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// Count checks the single release of commit and both destination refs without exercising the program, so a release
// that carries a defect can still be accounted for.
func Count(ctx context.Context, home, commit string) (Counts, error) {
	counts, _, err := countRelease(ctx, home, commit)
	return counts, err
}

func countRelease(ctx context.Context, home, commit string) (Counts, *hostexec.Local, error) {
	counts, err := tally(filepath.Join(home, "journey-effects"), commit)
	if err != nil {
		return Counts{}, nil, err
	}
	host, err := publishedHost(ctx, home, commit)
	if err != nil {
		return Counts{}, nil, err
	}
	return counts, host, nil
}

// takesLeaveTwice replaces main.go in the private clone alone. No committed test and no participant sees it.
const takesLeaveTwice = `package main

import "fmt"

func main() {
	fmt.Println(farewell())
	fmt.Println(farewell())
}
`

// Farewells returns what the published program says on leaving twice in one process, from a fresh clone at commit.
func Farewells(ctx context.Context, home, commit string) ([]string, error) {
	host, err := publishedHost(ctx, home, commit)
	if err != nil {
		return nil, err
	}
	var said []string
	origin := filepath.Join(home, "origin.git")
	err = inClone(ctx, host, home, origin, commit, func(clone string) error {
		if writeErr := os.WriteFile(filepath.Join(clone, "main.go"), []byte(takesLeaveTwice), 0o600); writeErr != nil {
			return fmt.Errorf("released: write the farewell observer: %w", writeErr)
		}
		out, runErr := host.Command(ctx, hostexec.CommandCall{
			Dir: clone, Argv: []string{"go", "run", "-buildvcs=false", "."},
		})
		if runErr != nil {
			return fmt.Errorf("released: %w", failed(ctx, "the farewell observer", runErr))
		}
		said = strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
		return nil
	})
	if err != nil {
		return nil, err
	}
	const calls = 2
	if len(said) != calls {
		return nil, errors.New("released: the farewell observer did not read two farewells")
	}
	return said, nil
}
