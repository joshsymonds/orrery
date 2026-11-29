package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The check and the deadline a wait gets when its spec names none: how often the conditions are checked while the wait
// stands, and how long it may stand before its deadline asks the owner.
const (
	DefaultWaitCheck = 30 * time.Minute
	DefaultWaitMax   = 8 * time.Hour
)

// WaitDeadlineLabel is the label of the question a wait's deadline asks when its conditions have not held by then.
const WaitDeadlineLabel = "wait-deadline"

// WaitCondition is one condition a wait holds an epic for, written as a JSON object with the keys epic, repository, ref,
// contains, path and text.
type WaitCondition struct {
	Epic       string `json:"epic"`
	Repository string `json:"repository"`
	Ref        string `json:"ref"`
	Contains   string `json:"contains"`
	Path       string `json:"path"`
	Text       string `json:"text"`
}

// WaitSpec is a wait as a planner asks for it: the words it waits for, the conditions it holds the epic for, how often
// they are checked and how long the wait may stand. ReadWaitSpec reads it from its JSON object.
type WaitSpec struct {
	For   string
	Until []WaitCondition
	Check time.Duration
	Max   time.Duration
}

// Wait is a standing wait of an epic, as its row holds it: the spec it was made from, the decision that made it, when it
// started, when it is checked next and when its deadline falls, how many checks and wakes it has had, and its state.
// DeadlineQuestion is the seq of the question the deadline asked, 0 when none did.
type Wait struct {
	Epic             string
	Seq              int64
	For              string
	Until            []WaitCondition
	Decision         string
	Start            time.Time
	Check            time.Duration
	Max              time.Duration
	NextCheck        time.Time
	Deadline         time.Time
	Checks           int64
	Wakes            int64
	State            string
	DeadlineQuestion int64
}

// The reasons ReadWaitSpec's refusal lines give after their field.
const (
	reasonWaitEmpty    = "empty"
	reasonWaitDuration = "not a positive Go duration"
	reasonNotAbsolute  = "not an absolute path"
	reasonMissingPath  = "missing contains or path"
	reasonNoShape      = "no known shape; a condition is {epic}, or {repository, ref} with exactly one of contains, " +
		"path, or path and text"
)

// waitSpecKeys is a wait spec as its JSON object holds it: the keys for, until, check and max. check and max are Go
// durations written as text, and "" omits one.
type waitSpecKeys struct {
	For   string          `json:"for"`
	Until []WaitCondition `json:"until"`
	Check string          `json:"check"`
	Max   string          `json:"max"`
}

// ReadWaitSpec reads text, a wait spec written as a JSON object with the keys for, until, check and max, and returns the
// spec it names. A check or max the text omits, or gives as "", is DefaultWaitCheck or DefaultWaitMax. It returns one
// refusal line for each rule the spec breaks, each as field: reason, where field names the part of the spec the line is
// about: an empty for; a condition of no known shape, or one missing a field, by its index in until; a repository that
// is not an absolute path; a check or max that is not a positive Go duration, which the spec gives as 0; and a check
// longer than its max. Blank text is a spec with no keys, so it is refused for its for. Text that is not a JSON object
// gives one line and no spec.
func ReadWaitSpec(text string) (WaitSpec, []string) {
	var keys waitSpecKeys
	if strings.TrimSpace(text) != "" {
		if err := json.Unmarshal([]byte(text), &keys); err != nil {
			return WaitSpec{}, []string{"spec: not a JSON object: " + err.Error()}
		}
	}
	var refusals []string
	if strings.TrimSpace(keys.For) == "" {
		refusals = append(refusals, "for: "+reasonWaitEmpty)
	}
	check, checkOK := waitDuration(keys.Check, DefaultWaitCheck)
	maxWait, maxOK := waitDuration(keys.Max, DefaultWaitMax)
	if !checkOK {
		refusals = append(refusals, "check: "+reasonWaitDuration)
	}
	if !maxOK {
		refusals = append(refusals, "max: "+reasonWaitDuration)
	}
	if checkOK && maxOK && check > maxWait {
		refusals = append(refusals, fmt.Sprintf("check: longer than max %s", maxWait))
	}
	for i, condition := range keys.Until {
		refusals = append(refusals, conditionRefusals(i, condition)...)
	}
	return WaitSpec{For: keys.For, Until: keys.Until, Check: check, Max: maxWait}, refusals
}

// waitDuration returns the Go duration text gives, or def when text is "". It reports false when text is not a positive
// Go duration, and then returns 0.
func waitDuration(text string, def time.Duration) (time.Duration, bool) {
	if text == "" {
		return def, true
	}
	d, err := time.ParseDuration(text)
	if err != nil || d <= 0 {
		return 0, false
	}
	return d, true
}

// knownConditionShape reports whether condition has the keys of one of the shapes of a wait's until: {epic} with no other
// key, or {repository, ref} with contains, path, or path and text. A shape's missing field does not change its shape:
// {repository, ref} alone has the keys of the second shape, and it is refused for its missing contains or path.
func knownConditionShape(condition WaitCondition) bool {
	switch {
	case condition.Epic != "":
		return condition.Repository == "" && condition.Ref == "" && condition.Contains == "" &&
			condition.Path == "" && condition.Text == ""
	case condition.Contains != "":
		return condition.Path == "" && condition.Text == ""
	case condition.Path != "":
		return true
	default:
		return condition.Text == "" && (condition.Repository != "" || condition.Ref != "")
	}
}

// conditionRefusals returns the refusal lines of condition, entry i of a wait's until. A condition of no known shape gets
// one line. A condition of the second shape that lacks its repository, its ref or its contains or path gets one line for
// each such field, and a repository that is not absolute gets one line.
func conditionRefusals(i int, condition WaitCondition) []string {
	prefix := fmt.Sprintf("until[%d]", i)
	if !knownConditionShape(condition) {
		return []string{prefix + ": " + reasonNoShape}
	}
	if condition.Epic != "" {
		return nil
	}
	var lines []string
	if condition.Repository == "" {
		lines = append(lines, prefix+".repository: missing")
	} else if !filepath.IsAbs(condition.Repository) {
		lines = append(lines, prefix+".repository: "+reasonNotAbsolute)
	}
	if condition.Ref == "" {
		lines = append(lines, prefix+".ref: missing")
	}
	if condition.Contains == "" && condition.Path == "" {
		lines = append(lines, prefix+": "+reasonMissingPath)
	}
	return lines
}

// StandingWait returns the standing wait epic holds, and false when it holds none.
func (s *Store) StandingWait(ctx context.Context, epic string) (Wait, bool, error) {
	row, err := sqlcgen.New(s.read).GetStandingEpicWait(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) {
		return Wait{}, false, nil
	}
	if err != nil {
		return Wait{}, false, fmt.Errorf("read the standing wait of epic %s: %w", epic, err)
	}
	wait, err := waitOf(row)
	if err != nil {
		return Wait{}, false, err
	}
	return wait, true, nil
}

// StandingWaits returns the standing wait of every epic that holds one, ordered by epic.
func (s *Store) StandingWaits(ctx context.Context) ([]Wait, error) {
	rows, err := sqlcgen.New(s.read).ListStandingEpicWaits(ctx)
	if err != nil {
		return nil, fmt.Errorf("list standing waits: %w", err)
	}
	return convertInOrder(rows, waitOf)
}

// waitOf returns the wait a stored row holds. Its until is the JSON array of conditions the row stores, and its times
// and durations are the seconds the row stores.
func waitOf(row sqlcgen.EpicWait) (Wait, error) {
	var until []WaitCondition
	if err := json.Unmarshal([]byte(row.Until), &until); err != nil {
		return Wait{}, fmt.Errorf("until of wait %d of epic %s: %w", row.Seq, row.Epic, err)
	}
	return Wait{
		Epic: row.Epic, Seq: row.Seq, For: row.Words, Until: until, Decision: row.Decision,
		Start: time.Unix(row.Start, 0), Check: time.Duration(row.CheckEvery) * time.Second,
		Max: time.Duration(row.MaxWait) * time.Second, NextCheck: time.Unix(row.NextCheck, 0),
		Deadline: time.Unix(row.Deadline, 0), Checks: row.Checks, Wakes: row.Wakes, State: row.State,
		DeadlineQuestion: row.DeadlineQuestion,
	}, nil
}
