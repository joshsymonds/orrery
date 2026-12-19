package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// BuildPass describes what the builder left behind. A sibling can move in
// the same drive in which another task loses its only source of progress.
type BuildPass struct {
	Moved   bool
	Tasks   []BuildObservation
	Problem string
}

// BuildObservation describes a task at the end of a pass. Position identifies
// the inputs, independently of volatile diagnostic text and dispatch activity.
type BuildObservation struct {
	Task, Generation                 int64
	From                             TaskBuild
	Base, Position, Problem, Waiting string
}

func (o BuildObservation) detail() string {
	why := o.Problem
	if why == "" {
		why = o.Waiting
	}
	stage := o.From.Stage
	if stage == "" {
		stage = "start"
	}
	return fmt.Sprintf("T%d %s at %s: %s", o.Task, stage, o.Base, why)
}

// Detail keeps the actual wait or failed operation on the host call.
func (p BuildPass) Detail() string {
	var lines []string
	if p.Problem != "" {
		lines = append(lines, p.Problem)
	}
	for _, o := range p.Tasks {
		if o.Problem != "" || o.Waiting != "" {
			lines = append(lines, o.detail())
		}
	}
	return CapTurnText(strings.Join(lines, "\n"))
}

func recordBuild(ctx context.Context, q *sqlcgen.Queries, id string, seq int64, pass BuildPass, at time.Time) error {
	active, err := q.BuildBlocks(ctx, id)
	if err != nil {
		return fmt.Errorf("read build blockages: %w", err)
	}
	prior := make(map[int64]sqlcgen.BuildBlocksRow, len(active))
	for _, row := range active {
		prior[row.Task] = row
	}
	episode := fmt.Sprintf("build:%d", seq)
	var lines []string
	for _, o := range pass.Tasks {
		added, recordErr := recordObservation(ctx, q, id, episode, o, prior[o.Task], at)
		if recordErr != nil {
			return recordErr
		}
		if added {
			lines = append(lines, o.detail())
		}
	}
	if len(lines) == 0 {
		return nil
	}
	cause := "Build blocked without a known wake. " + strings.Join(lines, "\n") +
		"\nDiagnose and recover it. Read change_get and proof_get for the exact evidence. " +
		"Owner (2026-12-11): “Intelligence over deterministic decision making, with my priorities explicitly provided.”"
	return insertTrigger(ctx, q, id, episode, CapTurnText(cause), at)
}

func recordObservation(
	ctx context.Context,
	q *sqlcgen.Queries,
	id, episode string,
	o BuildObservation,
	prior sqlcgen.BuildBlocksRow,
	at time.Time,
) (bool, error) {
	if o.Problem == "" && prior.Episode == "" {
		return false, nil
	}
	task, err := q.GetEpicTask(ctx, sqlcgen.GetEpicTaskParams{Epic: id, Seq: o.Task})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check blocked task: %w", err)
	}
	if task.Status != "open" || task.Generation != o.Generation || buildOf(task) != o.From {
		return false, nil
	}
	if prior.Episode != "" && (o.Position != prior.Position || o.Problem == "") {
		if err = q.ForgetBuildBlock(ctx, sqlcgen.ForgetBuildBlockParams{ChangeID: id, Task: o.Task}); err != nil {
			return false, fmt.Errorf("clear build blockage: %w", err)
		}
		prior = sqlcgen.BuildBlocksRow{}
	}
	if o.Problem == "" {
		return false, nil
	}
	problem := CapTurnText(o.detail())
	if prior.Episode == "" {
		if err = q.AddBuildBlock(
			ctx,
			sqlcgen.AddBuildBlockParams{
				ChangeID: id,
				Task:     o.Task,
				Position: o.Position,
				Episode:  episode,
				Problem:  problem,
				Since:    at.Unix(),
				Observed: at.Unix(),
			},
		); err != nil {
			return false, fmt.Errorf("record build blockage: %w", err)
		}
		return true, nil
	}
	return false, repeatObservation(ctx, q, prior, problem, at)
}

func repeatObservation(
	ctx context.Context,
	q *sqlcgen.Queries,
	prior sqlcgen.BuildBlocksRow,
	problem string,
	at time.Time,
) error {
	if err := q.ObserveBuildBlock(
		ctx,
		sqlcgen.ObserveBuildBlockParams{
			ChangeID: prior.ChangeID,
			Task:     prior.Task,
			Observed: at.Unix(),
			Problem:  problem,
		},
	); err != nil {
		return fmt.Errorf("update build observation: %w", err)
	}
	if prior.State == "consumed" && prior.Attention == "" {
		if err := q.EscalateBuildBlock(
			withEpicEvent(ctx),
			sqlcgen.EscalateBuildBlockParams{
				ChangeID:  prior.ChangeID,
				Episode:   prior.Episode,
				Attention: "Still blocked after planner assessment.",
			},
		); err != nil {
			return fmt.Errorf("route build blockage: %w", err)
		}
	}
	return nil
}

// BuildPlannerUnavailable gives the Director responsibility when a planner
// cannot claim or resume the turn that should assess a blocked build.
func (s *Store) BuildPlannerUnavailable(ctx context.Context, id string, turn int64, reason string) error {
	return s.write(ctx, func(q *sqlcgen.Queries) error { return plannerUnavailable(ctx, q, id, turn, reason) })
}

func plannerUnavailable(ctx context.Context, q *sqlcgen.Queries, id string, turn int64, reason string) error {
	if err := q.BuildPlannerUnavailable(withEpicEvent(ctx), sqlcgen.BuildPlannerUnavailableParams{
		ChangeID: id, Turn: turn, Reason: CapTurnText("Planner unavailable: " + reason),
	}); err != nil {
		return fmt.Errorf("report unavailable planner: %w", err)
	}
	return nil
}

// buildEvents routes one digest per affected Change and episode. A later
// observation, revised wording or resolved sibling never changes the event id.
func buildEvents(ctx context.Context, q *sqlcgen.Queries, events []DesignEvent) ([]DesignEvent, error) {
	rows, err := q.ListBuildAttention(ctx)
	if err != nil {
		return nil, fmt.Errorf("read build attention: %w", err)
	}
	for len(rows) > 0 {
		head := rows[0]
		var problems, tasks []string
		for len(rows) > 0 && rows[0].ChangeID == head.ChangeID && rows[0].Episode == head.Episode {
			tasks = append(tasks, fmt.Sprintf("T%d", rows[0].Task))
			problems = append(problems, rows[0].Problem)
			rows = rows[1:]
		}
		if !LivePhase(head.Phase) {
			continue
		}
		text := fmt.Sprintf(
			"Contract %s v%d Plan %d, Change %s blocked since %s (%s). "+
				"Read plan_get, change_get history and proof_get. Coordinate recovery with the planner. "+
				"Owner (2026-12-12): involve me only for meaningful agreement threats, changes or exceptional scope.\n%s\n%s",
			head.Contract,
			head.Version,
			head.Revision,
			head.ChangeID,
			time.Unix(head.Since, 0).UTC().Format(time.RFC3339),
			strings.Join(tasks, ", "),
			head.Attention,
			strings.Join(problems, "\n"),
		)
		events, err = appendBuildEvent(
			ctx,
			q,
			events,
			"delivery:"+head.Contract+":"+head.ChangeID+":"+head.Episode,
			DesignLogLine{
				Design: head.Design,
				Maker:  LogMakerOrreryd,
				What:   deliveryKey,
				IDs:    []string{head.Contract, head.ChangeID},
				Words:  CapTurnText(text),
				At:     head.Since,
			},
		)
		if err != nil {
			return nil, err
		}
	}
	return events, nil
}

func appendBuildEvent(
	ctx context.Context,
	queries *sqlcgen.Queries,
	events []DesignEvent,
	id string,
	line DesignLogLine,
) ([]DesignEvent, error) {
	working, readErr := readDesignConversation(ctx, queries, line.Design)
	if readErr != nil {
		return nil, readErr
	}
	session, readErr := queries.GetSession(ctx, working)
	if errors.Is(readErr, sql.ErrNoRows) {
		return events, nil
	}
	if readErr != nil {
		return nil, fmt.Errorf("read delivery recipient: %w", readErr)
	}
	marked, markErr := callerEventMarkedIn(ctx, queries, id, working)
	if markErr != nil {
		return nil, markErr
	}
	if !marked {
		events = append(
			events,
			DesignEvent{
				ID: id,
				Recipient: CallerSession{
					ID:     session.ID,
					Kind:   session.Kind,
					Server: session.Server,
					Pane:   session.Pane,
					State:  session.State,
				},
				Line: line,
			},
		)
	}
	return events, nil
}
