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

// plannerWaitOf returns the spec a stored wait action holds, with its check and max read from seconds.
func plannerWaitOf(row sqlcgen.PlannerActionWait) (WaitSpec, error) {
	until, err := decodeList[WaitCondition](row.Until)
	if err != nil {
		return WaitSpec{}, fmt.Errorf("until of wait action %d of turn %d of epic %s: %w",
			row.Position, row.Turn, row.Epic, err)
	}
	return WaitSpec{
		For: row.Words, Until: until, Check: time.Duration(row.CheckEvery) * time.Second,
		Max: time.Duration(row.MaxWait) * time.Second,
	}, nil
}

// insertPlannerWait stores the spec of the wait action at position of turn of epic in the caller's write, as
// planner_action_waits holds it.
func insertPlannerWait(
	ctx context.Context, queries *sqlcgen.Queries, epic string, turn, position int64, spec WaitSpec,
) error {
	until, err := encodeList(spec.Until)
	if err != nil {
		return fmt.Errorf("until of wait action %d of turn %d of epic %s: %w", position, turn, epic, err)
	}
	if err = queries.InsertPlannerActionWait(ctx, sqlcgen.InsertPlannerActionWaitParams{
		Epic: epic, Turn: turn, Position: position, Words: spec.For, Until: until,
		CheckEvery: wholeSeconds(spec.Check), MaxWait: wholeSeconds(spec.Max),
	}); err != nil {
		return fmt.Errorf("insert wait action %d of turn %d of epic %s: %w", position, turn, epic, err)
	}
	return nil
}

// wholeSeconds returns d in whole seconds, rounded up, so that a positive duration stays positive in the seconds a row
// holds.
func wholeSeconds(d time.Duration) int64 {
	return int64((d + time.Second - 1) / time.Second)
}

// takeWait stores action's wait in the caller's write, as CarryOutAction describes. The wait stands for its epic with
// action's words and conditions, decided by action's decision, and starts at at, with its next check at start plus check
// and its deadline at start plus max. A wait already standing is ended by this one in the same write, and this one keeps
// that wait's start, so its deadline is that start plus its own max. The tell names the words, each condition, the next
// check and the deadline, and that epic_retry wakes the planner at once. The epic's park and phase are not touched.
//
// A condition that names the acting epic, or an epic no store holds, is a RefusalError, and writes nothing.
func takeWait(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time) error {
	if err := refuseWaitConditions(ctx, queries, action); err != nil {
		return err
	}
	start := at.Unix()
	standing, found, err := standingWaitRow(ctx, queries, action.Epic)
	if err != nil {
		return err
	}
	if found {
		start = standing.Start
		err = endStandingWait(ctx, queries, action.Epic, actionDecisionID(action), at)
		if err != nil {
			return err
		}
	}
	highest, err := queries.MaxEpicWaitSeq(ctx, action.Epic)
	if err != nil {
		return fmt.Errorf("read waits of epic %s: %w", action.Epic, err)
	}
	until, err := encodeList(action.Wait.Until)
	if err != nil {
		return fmt.Errorf("until of wait of action %s of epic %s: %w", actionDecisionID(action), action.Epic, err)
	}
	check, maxWait := wholeSeconds(action.Wait.Check), wholeSeconds(action.Wait.Max)
	next, deadline := start+check, start+maxWait
	if err = queries.InsertEpicWait(ctx, sqlcgen.InsertEpicWaitParams{
		Epic: action.Epic, Seq: highest + 1, Words: action.Wait.For, Until: until, Decision: actionDecisionID(action),
		Start: start, CheckEvery: check, MaxWait: maxWait, NextCheck: next, Deadline: deadline,
	}); err != nil {
		return fmt.Errorf("insert wait %d of epic %s: %w", highest+1, action.Epic, err)
	}
	return insertTell(ctx, queries, action.Epic, waitTell(action.Wait.For, action.Wait.Until, next, deadline), at)
}

// refuseWaitConditions returns the RefusalError of the first condition of action's wait that names the epic action acts
// on, or an epic that no store holds. A condition that names no epic is not checked here.
func refuseWaitConditions(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction) error {
	for i, condition := range action.Wait.Until {
		if condition.Epic == "" {
			continue
		}
		if condition.Epic == action.Epic {
			return RefusalError(fmt.Sprintf(
				"until[%d] names epic %s, the epic this wait holds; a wait cannot hold its epic on its own",
				i, condition.Epic))
		}
		_, err := epicHead(ctx, queries, condition.Epic)
		if errors.Is(err, ErrNoEpic) {
			return RefusalError(fmt.Sprintf("until[%d] names epic %s, which does not exist", i, condition.Epic))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// standingWaitRow returns the stored standing wait of epic in the caller's write, and false when it holds none.
func standingWaitRow(
	ctx context.Context, queries *sqlcgen.Queries, epic string,
) (sqlcgen.EpicWait, bool, error) {
	row, err := queries.GetStandingEpicWait(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.EpicWait{}, false, nil
	}
	if err != nil {
		return sqlcgen.EpicWait{}, false, fmt.Errorf("read the standing wait of epic %s: %w", epic, err)
	}
	return row, true, nil
}

// endStandingWait ends the standing wait of epic in the caller's write, if it holds one, at at. ended_by names what ended
// it: the decision of the action that ended it, or ActionClose for an epic close. An epic with none is left as it is.
func endStandingWait(ctx context.Context, queries *sqlcgen.Queries, epic, endedBy string, at time.Time) error {
	if err := queries.EndStandingEpicWait(ctx, sqlcgen.EndStandingEpicWaitParams{
		Ended: at.Unix(), EndedBy: endedBy, Epic: epic,
	}); err != nil {
		return fmt.Errorf("end the standing wait of epic %s: %w", epic, err)
	}
	return nil
}

// endWaitOfAction ends the standing wait of action's epic in the caller's write, as a taken action other than a wait
// does: the decision of action is what ended it. A wait is left as it is, since takeWait replaces a standing wait with its
// own.
func endWaitOfAction(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time) error {
	if action.Kind == ActionWait {
		return nil
	}
	return endStandingWait(ctx, queries, action.Epic, actionDecisionID(action), at)
}

// waitTell is the tell a stored wait adds: the words it waits for, its conditions when it has any, the next check and the
// deadline, and that epic_retry wakes the planner at once.
func waitTell(words string, until []WaitCondition, next, deadline int64) string {
	text := fmt.Sprintf("Waiting for %q.", words)
	if len(until) > 0 {
		texts := make([]string, 0, len(until))
		for _, condition := range until {
			texts = append(texts, conditionText(condition))
		}
		text += " Conditions: " + strings.Join(texts, "; ") + "."
	}
	return text + fmt.Sprintf(" Next check %s, deadline %s. epic_retry wakes the planner at once.",
		clockOf(next), clockOf(deadline))
}

// conditionText names one condition of a wait: the epic it holds the wait for, or the ref of its repository with what
// its shape checks, contains or a path, and text in the path.
func conditionText(condition WaitCondition) string {
	if condition.Epic != "" {
		return "epic " + condition.Epic
	}
	ref := fmt.Sprintf("ref %s of %s", condition.Ref, condition.Repository)
	switch {
	case condition.Contains != "":
		return fmt.Sprintf("%s contains %q", ref, condition.Contains)
	case condition.Text != "":
		return fmt.Sprintf("%s, path %s, text %q", ref, condition.Path, condition.Text)
	default:
		return fmt.Sprintf("%s, path %s", ref, condition.Path)
	}
}

// clockOf formats the unix second as the UTC time a tell names.
func clockOf(second int64) string {
	return time.Unix(second, 0).UTC().Format(time.RFC3339)
}

// waitCheckLabel starts the id of the trigger a wait check adds: wait-check:<seq>:<n>.
const waitCheckLabel = "wait-check"

// CheckWait runs the check of the standing wait seq of epic at at, in one write. A wait that is not standing, or that is
// not seq, is not checked and writes nothing, so it returns false. A check counts one more check, and moves the next check
// to the stored next check plus one interval, or to at plus one interval when that first would not be after at, so a check
// due in the past fires once. It adds the pending trigger wait-check:<seq>:<n>, with n the checks the wait had plus one,
// whose cause is waitCheckCause. It returns the next check it moved the wait to, and true when it checked.
func (s *Store) CheckWait(ctx context.Context, epic string, seq int64, at time.Time) (time.Time, bool, error) {
	var next time.Time
	var checked bool
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		var err error
		next, checked, err = checkStandingWait(ctx, queries, epic, seq, at)
		return err
	})
	if err != nil {
		return time.Time{}, false, err
	}
	return next, checked, nil
}

// checkStandingWait runs CheckWait in the caller's write.
func checkStandingWait(
	ctx context.Context, queries *sqlcgen.Queries, epic string, seq int64, at time.Time,
) (time.Time, bool, error) {
	row, found, err := standingWaitRow(ctx, queries, epic)
	if err != nil {
		return time.Time{}, false, err
	}
	if !found || row.Seq != seq {
		return time.Time{}, false, nil
	}
	checks := row.Checks + 1
	next := row.NextCheck + row.CheckEvery
	if next <= at.Unix() {
		next = at.Unix() + row.CheckEvery
	}
	if err = queries.CheckEpicWait(ctx, sqlcgen.CheckEpicWaitParams{
		Checks: checks, NextCheck: next, Epic: epic, Seq: seq,
	}); err != nil {
		return time.Time{}, false, fmt.Errorf("check wait %d of epic %s: %w", seq, epic, err)
	}
	cause, err := waitCheckCause(row, checks, at)
	if err != nil {
		return time.Time{}, false, err
	}
	id := fmt.Sprintf("%s:%d:%d", waitCheckLabel, seq, checks)
	err = insertTrigger(ctx, queries, epic, id, cause, at)
	if err != nil {
		return time.Time{}, false, err
	}
	return time.Unix(next, 0), true, nil
}

// waitCheckCause is the cause of check number checks of the wait row holds, checked at at. It names what the wait is for,
// each condition with the reading it last showed (seen, in the order of until) or that it is not read yet, what changed
// since the last check, and the time left to the deadline, or that the deadline has passed.
func waitCheckCause(row sqlcgen.EpicWait, checks int64, at time.Time) (string, error) {
	wait, err := waitOf(row)
	if err != nil {
		return "", err
	}
	seen, err := decodeList[string](row.Seen)
	if err != nil {
		return "", fmt.Errorf("seen of wait %d of epic %s: %w", row.Seq, row.Epic, err)
	}
	text := fmt.Sprintf("Check %d of wait %d, for %q.", checks, row.Seq, wait.For)
	if len(wait.Until) > 0 {
		readings := make([]string, 0, len(wait.Until))
		for i, condition := range wait.Until {
			reading := "not read yet"
			if i < len(seen) && seen[i] != "" {
				reading = fmt.Sprintf("last read %q", seen[i])
			}
			readings = append(readings, conditionText(condition)+": "+reading)
		}
		text += " Conditions as last read: " + strings.Join(readings, "; ") + "."
	}
	text += " Changed since the last check: the conditions are read again when this check wakes the epic, and a reading" +
		" that differs from the last read above is the change."
	left := "the deadline has passed"
	if remaining := row.Deadline - at.Unix(); remaining > 0 {
		left = (time.Duration(remaining) * time.Second).String()
	}
	return text + " Time left to the deadline: " + left + ".", nil
}
