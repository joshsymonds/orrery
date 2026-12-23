package enginehost

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// ErrBadCheckRead reports a ReadStepCheck request that names no check the step ran, or a round the check did not run
// in.
var ErrBadCheckRead = errors.New("step check read is refused")

// checkDetailLimit is the most runes a check's detail holds.
const checkDetailLimit = 4000

// readStepCheck returns the check of row that req names.
func readStepCheck(row store.StepRow, req *v1.ReadStepCheckRequest) (*v1.ReadStepCheckResponse, error) {
	check, err := pickStepCheck(row, req.GetCheck(), req.GetRound())
	if err != nil {
		return nil, err
	}
	round, err := uint32Count(check.Round)
	if err != nil {
		return nil, err
	}
	return &v1.ReadStepCheckResponse{
		Round:  round,
		Name:   check.Name,
		Ok:     check.OK,
		Detail: cutRunes(check.Detail, checkDetailLimit),
	}, nil
}

// pickStepCheck returns the check of row named name in round. Round zero picks the named check's last round. A name that
// no check of row has, or a round the name did not run in, is refused, and the refusal names the checks or the rounds.
func pickStepCheck(row store.StepRow, name string, round uint32) (store.StepCheck, error) {
	var named []store.StepCheck
	for _, check := range row.Checks {
		if check.Name == name {
			named = append(named, check)
		}
	}
	if len(named) == 0 {
		return store.StepCheck{}, fmt.Errorf("%w: step %s has no check %q; its checks are %s",
			ErrBadCheckRead, row.ID, name, checkNames(row.Checks))
	}
	if round == 0 {
		last := named[0]
		for _, check := range named[1:] {
			if check.Round >= last.Round {
				last = check
			}
		}
		return last, nil
	}
	for _, check := range named {
		if int64(check.Round) == int64(round) {
			return check, nil
		}
	}
	return store.StepCheck{}, fmt.Errorf("%w: check %q did not run in round %d; it ran in rounds %s",
		ErrBadCheckRead, name, round, roundList(named))
}

// checkNames returns the distinct names of checks, comma-separated in the order each first appears, or none when there are
// no checks.
func checkNames(checks []store.StepCheck) string {
	names := make([]string, 0, len(checks))
	for _, check := range checks {
		names = append(names, check.Name)
	}
	return listOrNone(distinct(names))
}

// roundList returns the distinct rounds of checks, comma-separated in the order each first appears.
func roundList(checks []store.StepCheck) string {
	rounds := make([]string, 0, len(checks))
	for _, check := range checks {
		rounds = append(rounds, strconv.Itoa(check.Round))
	}
	return strings.Join(distinct(rounds), ", ")
}

// listOrNone returns names comma-separated, or none when there are none.
func listOrNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// distinct returns the values of values, each once, in the order each first appears.
func distinct[T comparable](values []T) []T {
	seen := make(map[T]bool, len(values))
	out := make([]T, 0, len(values))
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}

// cutRunes returns text when it holds at most limit runes. Otherwise it returns the first limit-1 runes and an ellipsis.
func cutRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit-1]) + "…"
}
