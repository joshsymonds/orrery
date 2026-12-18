package timeline

import (
	"errors"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// Evidence is one case's final result, including both the externally observed
// lifetime of the sandbox and the timeline measured inside it.
type Evidence struct {
	journeys.Result
	Elapsed time.Duration `json:"elapsed"`
	Time    Summary       `json:"timing"`
}

// Report checks the child against the parent's independent selection. Preserve
// partial events on process failure, never the raw error or private data.
func Report(
	sc journeys.Scenario,
	revision string,
	res journeys.Result,
	runErr error,
	elapsed time.Duration,
) (Evidence, error) {
	timing, err := Summarize(res.Events)
	failure := res.Failure
	switch {
	case runErr != nil:
		failure = "lost child"
		if n := len(res.Events); n > 0 {
			last := res.Events[n-1]
			failure = strings.Join([]string{failure, last.Source, last.Name, last.Phase}, " ")
		}
	case res.Version != 1 || res.Name != sc.Name || res.Revision != revision:
		failure = "mismatched case, revision or schema"
	case err != nil || len(res.Events) == 0:
		failure = "invalid or absent observations"
	case !res.Passed && failure == "":
		failure = "unsuccessful case"
	case failure == "":
		if checkErr := journeys.Verify(sc.Required, res.Checks); checkErr != nil {
			failure = checkErr.Error()
		}
	}
	res.Name, res.Revision, res.Version = sc.Name, revision, 1
	res.Failure, res.Passed = failure, failure == ""
	evidence := Evidence{Result: res, Elapsed: elapsed, Time: timing}
	if failure != "" {
		return evidence, errors.New(failure)
	}
	return evidence, nil
}
