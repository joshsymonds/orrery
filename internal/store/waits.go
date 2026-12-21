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
// contains, path, text and task. A condition gives exactly one of epic, a ref condition, or task: task is the number of
// a task of the waiting epic, which holds once that task is integrated.
type WaitCondition struct {
	Epic       string `json:"epic"`
	Repository string `json:"repository"`
	Ref        string `json:"ref"`
	Contains   string `json:"contains"`
	Path       string `json:"path"`
	Text       string `json:"text"`
	Task       int64  `json:"task"`
}

// WaitSpec is a wait as a planner asks for it: the words it waits for, the conditions it holds the epic for, how often
// they are checked and how long the wait may stand. ReadWaitSpec reads it from its JSON object.
type WaitSpec struct {
	For   string
	Until []WaitCondition
	Check time.Duration
	Max   time.Duration
}

// WaitTimes are the check and the max an answer names for the wait its choice holds the epic to. Each is zero for none,
// so the choice's own time applies, or the default when the choice names none either.
type WaitTimes struct {
	Check time.Duration
	Max   time.Duration
}

// Wait is a standing wait of an epic, as its row holds it: the spec it was made from, the decision that made it, when
// it started, when it is checked next and when its deadline falls, how many checks and wakes it has had, what each
// condition last showed, and its state. Seen holds the phase each condition of Until last showed, in the order of
// Until, for the sights the wait has woken the planner for. DeadlineQuestion is the seq of the question the deadline
// asked, 0 when none did.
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
	Seen             []string
	State            string
	DeadlineQuestion int64
}

// SawPhase reports whether the wait has woken the planner for condition, its index in Until, at phase: the phase the
// condition last showed is phase.
func (w Wait) SawPhase(condition int, phase string) bool {
	return condition < len(w.Seen) && w.Seen[condition] == phase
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

// knownConditionShape reports whether condition has the keys of one of the shapes of a wait's until: {epic} or {task} with
// no other key, or {repository, ref} with contains, path, or path and text. A shape's missing field does not change its
// shape: {repository, ref} alone has the keys of the second shape, and it is refused for its missing contains or path.
func knownConditionShape(condition WaitCondition) bool {
	switch {
	case condition.Task != 0:
		return condition.Epic == "" && !hasRefFields(condition)
	case condition.Epic != "":
		return !hasRefFields(condition)
	case condition.Contains != "":
		return condition.Path == "" && condition.Text == ""
	case condition.Path != "":
		return true
	default:
		return condition.Text == "" && (condition.Repository != "" || condition.Ref != "")
	}
}

// hasRefFields reports whether condition names any of the fields of a ref condition: repository, ref, contains, path or
// text.
func hasRefFields(condition WaitCondition) bool {
	return condition.Repository != "" || condition.Ref != "" || condition.Contains != "" || condition.Path != "" ||
		condition.Text != ""
}

// conditionRefusals returns the refusal lines of condition, entry i of a wait's until. A condition of no known shape gets
// one line. An epic or task condition of a known shape gets none. A condition of the second shape that lacks its
// repository, its ref or its contains or path gets one line for each such field, and a repository that is not absolute
// gets one line.
func conditionRefusals(i int, condition WaitCondition) []string {
	prefix := fmt.Sprintf("until[%d]", i)
	if !knownConditionShape(condition) {
		return []string{prefix + ": " + reasonNoShape}
	}
	if condition.Epic != "" || condition.Task != 0 {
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
	var seen []string
	if err := json.Unmarshal([]byte(row.Seen), &seen); err != nil {
		return Wait{}, fmt.Errorf("seen of wait %d of epic %s: %w", row.Seq, row.Epic, err)
	}
	return Wait{
		Epic: row.Epic, Seq: row.Seq, For: row.Words, Until: until, Decision: row.Decision,
		Start: time.Unix(row.Start, 0), Check: time.Duration(row.CheckEvery) * time.Second,
		Max: time.Duration(row.MaxWait) * time.Second, NextCheck: time.Unix(row.NextCheck, 0),
		Deadline: time.Unix(row.Deadline, 0), Checks: row.Checks, Wakes: row.Wakes, Seen: seen, State: row.State,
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
// check and the deadline, and that change_retry wakes the planner at once. The epic's park and phase are not touched.
//
// A condition that names the acting epic, or an epic no store holds, is a RefusalError, and writes nothing.
func takeWait(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time) error {
	if err := refuseWaitConditions(ctx, queries, action.Epic, action.Wait.Until); err != nil {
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

// insertAnswerWait stores the wait an answer to a question holds the epic to, decided by decision and starting at at,
// in the caller's write. The epic's standing wait, if it has one, ends in the same write, decided by decision too,
// since an epic holds one standing wait at a time. The answer adds no trigger and no tell: the wait's first check is
// what wakes the planner.
func insertAnswerWait(
	ctx context.Context, queries *sqlcgen.Queries, epic, decision string, spec WaitSpec, at time.Time,
) error {
	if err := endStandingWait(ctx, queries, epic, decision, at); err != nil {
		return err
	}
	_, _, err := insertStandingWait(ctx, queries, epic, decision, spec, at.Unix())
	return err
}

// insertStandingWait stores spec as a standing wait of epic, decided by decision and starting at start, in the caller's
// write. Its next check is start plus its check, and its deadline start plus its max. It returns those two times as
// unix seconds, so a tell can name them. The wait takes the seq after the epic's highest.
func insertStandingWait(
	ctx context.Context, queries *sqlcgen.Queries, epic, decision string, spec WaitSpec, start int64,
) (int64, int64, error) {
	highest, err := queries.MaxEpicWaitSeq(ctx, epic)
	if err != nil {
		return 0, 0, fmt.Errorf("read waits of epic %s: %w", epic, err)
	}
	until, err := encodeList(spec.Until)
	if err != nil {
		return 0, 0, fmt.Errorf("until of wait of decision %s of epic %s: %w", decision, epic, err)
	}
	check, maxWait := wholeSeconds(spec.Check), wholeSeconds(spec.Max)
	next, deadline := start+check, start+maxWait
	if err = queries.InsertEpicWait(ctx, sqlcgen.InsertEpicWaitParams{
		Epic: epic, Seq: highest + 1, Words: spec.For, Until: until, Decision: decision,
		Start: start, CheckEvery: check, MaxWait: maxWait, NextCheck: next, Deadline: deadline,
	}); err != nil {
		return 0, 0, fmt.Errorf("insert wait %d of epic %s: %w", highest+1, epic, err)
	}
	return next, deadline, nil
}

// refuseWaitConditions returns the RefusalError of the first of until that names epic, the epic the wait holds, or an
// epic that no store holds. A condition that names no epic is not checked here.
func refuseWaitConditions(ctx context.Context, queries *sqlcgen.Queries, epic string, until []WaitCondition) error {
	for i, condition := range until {
		if condition.Epic == "" {
			continue
		}
		if condition.Epic == epic {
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
// it: the decision of the action that ended it, or ActionClose for an epic close. An epic with none is left as it is. A
// wait whose deadline question is open overtakes that question in the same write, since the wait it asks about has ended
// (overtakeDeadlineQuestion).
func endStandingWait(ctx context.Context, queries *sqlcgen.Queries, epic, endedBy string, at time.Time) error {
	wait, found, err := standingWaitIn(ctx, queries, epic)
	if err != nil {
		return err
	}
	if err = queries.EndStandingEpicWait(ctx, sqlcgen.EndStandingEpicWaitParams{
		Ended: at.Unix(), EndedBy: endedBy, Epic: epic,
	}); err != nil {
		return fmt.Errorf("end the standing wait of epic %s: %w", epic, err)
	}
	if !found || wait.DeadlineQuestion == 0 {
		return nil
	}
	return overtakeDeadlineQuestion(ctx, queries, epic, wait, endedBy, at)
}

// endWaitOfAction ends the standing wait of action's epic in the caller's write, as a taken action other than a wait
// does: the decision of action is what ended it. A wait is left as it is, since takeWait replaces a standing wait with its
// own.
func endWaitOfAction(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time) error {
	if action.Kind == ActionWait || action.Kind == ActionPlanReview {
		return nil
	}
	return endStandingWait(ctx, queries, action.Epic, actionDecisionID(action), at)
}

// waitTell is the tell a stored wait adds: the words it waits for, its conditions when it has any, the next check and the
// deadline, and that change_retry wakes the planner at once.
func waitTell(words string, until []WaitCondition, next, deadline int64) string {
	text := fmt.Sprintf("Waiting for %q.", words)
	if len(until) > 0 {
		texts := make([]string, 0, len(until))
		for _, condition := range until {
			texts = append(texts, conditionText(condition))
		}
		text += " Conditions: " + strings.Join(texts, "; ") + "."
	}
	return text + fmt.Sprintf(" Next check %s, deadline %s. change_retry wakes the planner at once.",
		clockOf(next), clockOf(deadline))
}

// conditionText names one condition of a wait: the epic it holds the wait for, the task of the waiting epic it holds the
// wait for, or the ref of its repository with what its shape checks, contains or a path, and text in the path.
func conditionText(condition WaitCondition) string {
	if condition.Epic != "" {
		return "epic " + condition.Epic
	}
	if condition.Task != 0 {
		return fmt.Sprintf("T%d integrated", condition.Task)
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

// WakeWait records what condition, the index in until of the standing wait seq of epic, saw, in one write. sight is the
// phase the condition's epic is in, for an epic condition, the reading of a ref condition (see HeldReading), or what a
// task condition saw of its task, such as "integrated". The wait keeps sight as the one it last saw, and when wake is
// set, the write also adds the pending trigger wait:<seq>:<n> that wakes the planner of epic, with n the wait's wakes
// plus one, and counts the wake. The wait stays standing until the planner acts. The trigger's cause names the wait's
// words, the condition, what it saw and the time left to the deadline.
// The write writes nothing when the wait is no longer standing or is not seq, when its deadline question is open (its
// conditions are no longer read), when sight is the one the wait already keeps for the condition, or when an epic
// condition's epic is no longer in sight's phase. An epic condition's epic that no store holds is ErrNoEpic.
func (s *Store) WakeWait(
	ctx context.Context, epic string, seq int64, condition int, sight string, wake bool, at time.Time,
) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		wait, found, err := standingWaitIn(ctx, queries, epic)
		if err != nil || !found || wait.Seq != seq || wait.DeadlineQuestion != 0 {
			return err
		}
		if condition < 0 || condition >= len(wait.Until) {
			return fmt.Errorf("condition %d of wait %d of epic %s is none of its conditions", condition, seq, epic)
		}
		current, err := sightIsCurrent(ctx, queries, wait, condition, sight)
		if err != nil || !current {
			return err
		}
		if condition < len(wait.Seen) && wait.Seen[condition] == sight {
			return nil
		}
		seen := make([]string, len(wait.Until))
		copy(seen, wait.Seen)
		seen[condition] = sight
		encoded, err := json.Marshal(seen)
		if err != nil {
			return fmt.Errorf("encode seen of wait %d of epic %s: %w", seq, epic, err)
		}
		wakes := wait.Wakes
		if wake {
			wakes++
		}
		if err = queries.SetEpicWaitWake(ctx, sqlcgen.SetEpicWaitWakeParams{
			Seen: string(encoded), Wakes: wakes, Epic: epic, Seq: seq,
		}); err != nil {
			return fmt.Errorf("record wake of wait %d of epic %s: %w", seq, epic, err)
		}
		if !wake {
			return nil
		}
		id := fmt.Sprintf("wait:%d:%d", seq, wakes)
		return insertTrigger(ctx, queries, epic, id, wakeCause(wait, condition, sight, at), at)
	})
}

// sightIsCurrent reports whether sight, what condition of wait saw, is still what the store holds: an epic condition's
// epic is still in sight's phase. A ref condition's sight is a reading, which is current as it was read.
func sightIsCurrent(
	ctx context.Context, queries *sqlcgen.Queries, wait Wait, condition int, sight string,
) (bool, error) {
	named := wait.Until[condition].Epic
	if named == "" {
		return true, nil
	}
	head, err := epicHead(ctx, queries, named)
	if err != nil {
		return false, err
	}
	return head.Phase == sight, nil
}

// wakeCause returns the cause of the trigger that wakes the planner for condition of wait, which saw sight at at: the
// wait's words, the condition, what it saw and the time left to the wait's deadline. An epic condition names its epic and
// the phase the epic is in. A task condition names its task, and sight is what the task showed. A ref condition names its
// repository and ref, and sight is what its read saw.
func wakeCause(wait Wait, condition int, sight string, at time.Time) string {
	left := max(wait.Deadline.Sub(at), 0)
	cond := wait.Until[condition]
	if cond.Epic != "" {
		return fmt.Sprintf(
			"Waiting for %q, and its condition {epic: %s} holds: the epic is %s. %s left to the deadline.",
			wait.For, cond.Epic, sight, left.Round(time.Second),
		)
	}
	if cond.Task != 0 {
		return fmt.Sprintf(
			"Waiting for %q, and its condition {task: %d} holds: T%d %s. %s left to the deadline.",
			wait.For, cond.Task, cond.Task, sight, left.Round(time.Second),
		)
	}
	return fmt.Sprintf(
		"Waiting for %q, and its condition {repository: %s, ref: %s} %s. %s left to the deadline.",
		wait.For, cond.Repository, cond.Ref, sight, left.Round(time.Second),
	)
}

// The readings a ref condition of a standing wait keeps as its seen reading, which a check's cause quotes. A reading that
// holds the condition, or says it could not be read, wakes the planner once: a read that makes such a reading wakes it
// only when the wait's last reading was neither (ReadingWakes). A reading that does not hold wakes nothing.
const (
	readingHolds   = "holds: "
	readingNotHeld = "does not hold: "
	readingUnread  = "cannot be read: "
)

// HeldReading is the reading of a ref condition that holds. detail names the ref and the commit it holds at.
func HeldReading(detail string) string {
	return readingHolds + detail
}

// NotHeldReading is the reading of a ref condition that does not hold. detail says what the read saw.
func NotHeldReading(detail string) string {
	return readingNotHeld + detail
}

// UnreadReading is the reading of a ref condition that could not be read. reason says why.
func UnreadReading(reason string) string {
	return readingUnread + reason
}

// ReadingWakes reports whether reading holds a ref condition or says it could not be read, the readings that wake the
// planner.
func ReadingWakes(reading string) bool {
	return strings.HasPrefix(reading, readingHolds) || ReadingUnread(reading)
}

// ReadingUnread reports whether reading says a ref condition could not be read. A wait reads no more for such a condition.
func ReadingUnread(reading string) bool {
	return strings.HasPrefix(reading, readingUnread)
}

// PassedReleaseRuns returns how many release runs of every epic passed. It moves when a release step passes, and the
// interpreter then reads the ref conditions of the standing waits again (see passRefs).
func (s *Store) PassedReleaseRuns(ctx context.Context) (int64, error) {
	var passed int64
	row := s.read.QueryRowContext(ctx, "SELECT COUNT(*) FROM epic_release_runs WHERE passed")
	if err := row.Scan(&passed); err != nil {
		return 0, fmt.Errorf("count passed release runs: %w", err)
	}
	return passed, nil
}

// standingWaitIn returns the standing wait epic holds, as the caller's write reads it, and false when it holds none.
func standingWaitIn(ctx context.Context, queries *sqlcgen.Queries, epic string) (Wait, bool, error) {
	row, err := queries.GetStandingEpicWait(ctx, epic)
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

// retryWaitingEpic retries epic in the caller's write, as RetryEpic does, and ends its standing wait first when it
// holds one. The wait ends in the same write as the retry, whatever the retry does, and an open deadline question of the
// wait is overtaken (endStandingWait). With no standing wait, it is retryEpicIn. When retryEpicIn refuses, the refusal
// changes nothing, and the write adds the pending trigger wait-retry:<seq>, which wakes the planner and says the retry
// ended the wait and changed nothing, in place of the refusal. Any other error is returned.
func retryWaitingEpic(ctx context.Context, queries *sqlcgen.Queries, epic string, maker Maker, at time.Time) error {
	wait, found, err := standingWaitIn(ctx, queries, epic)
	if err != nil {
		return err
	}
	if !found {
		return retryEpicIn(ctx, queries, epic, at)
	}
	by := "retry by " + maker.Phrase()
	err = endStandingWait(ctx, queries, epic, by, at)
	if err != nil {
		return err
	}
	err = retryEpicIn(ctx, queries, epic, at)
	var refusal RefusalError
	if !errors.As(err, &refusal) {
		return err
	}
	cause := fmt.Sprintf(
		"Retry by %s ended the wait for %q, and changed nothing: %s.",
		maker.Phrase(),
		wait.For,
		refusal,
	)
	return insertTrigger(ctx, queries, epic, fmt.Sprintf("wait-retry:%d", wait.Seq), cause, at)
}

// waitCheckLabel starts the id of the trigger a wait check adds: wait-check:<seq>:<n>.
const waitCheckLabel = "wait-check"

// CheckWait runs the check of the standing wait seq of epic at at, in one write. A wait that is not standing, that is not
// seq, or whose deadline question is open, is not checked and writes nothing, so it returns false. A check counts one more
// check, and moves the next check to the stored next check plus one interval, or to at plus one interval when that first
// would not be after at, so a check due in the past fires once. It adds the pending trigger wait-check:<seq>:<n>, with n
// the checks the wait had plus one, whose cause is waitCheckCause. It returns the next check it moved the wait to, and
// true when it checked.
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
	if !found || row.Seq != seq || row.DeadlineQuestion != 0 {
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
	if readings := conditionsAsRead(wait.Until, seen); readings != "" {
		text += " " + readings
	}
	text += " Changed since the last check: the conditions are read again when this check wakes the epic, and a reading" +
		" that differs from the last read above is the change."
	left := "the deadline has passed"
	if remaining := row.Deadline - at.Unix(); remaining > 0 {
		left = (time.Duration(remaining) * time.Second).String()
	}
	return text + " Time left to the deadline: " + left + ".", nil
}

// conditionsAsRead names each condition of until with the reading it last showed, seen in the order of until, as the
// sentence "Conditions as last read: ..." that a check's cause and a deadline question's text both give. It is "" when until
// holds no condition.
func conditionsAsRead(until []WaitCondition, seen []string) string {
	if len(until) == 0 {
		return ""
	}
	readings := make([]string, 0, len(until))
	for i, condition := range until {
		reading := "not read yet"
		if i < len(seen) && seen[i] != "" {
			reading = fmt.Sprintf("last read %q", seen[i])
		}
		readings = append(readings, conditionText(condition)+": "+reading)
	}
	return "Conditions as last read: " + strings.Join(readings, "; ") + "."
}
