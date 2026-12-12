package build

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// EscalationStore is the store the build's escalation reads: the epic a step belongs to, and the measured run times of a
// project's commands. *store.Store satisfies it.
type EscalationStore interface {
	Epic(ctx context.Context, id string) (store.ChangeRow, error)
	MeasuredDurations(ctx context.Context, project string) ([]store.MeasuredDuration, error)
}

// ProjectFunc returns the project an epic's gate runs are recorded under.
type ProjectFunc func(ctx context.Context, epic store.ChangeRow) (string, error)

// WatchEscalation returns the StepsConfig.Escalation of the build's steps, which reads st and names the epics' projects
// with project. A step is offered the escalate verdict only while it is the current build step of an open task of its
// epic, in stage implement, so an implementer's step is the only one that may be stopped and handed to its task's
// orchestrator as a request (decideImplement). Any other step, a step with no epic or no task, and a step of an epic
// that is not stored are offered nothing. A step that is offered is told its rulings, the decisions the orchestrator
// carried out on the epic's escalated requests (escalationRulings), and the measured durations of its project's
// commands (durationLines).
func WatchEscalation(
	st EscalationStore, project ProjectFunc,
) func(ctx context.Context, epic, task, step string) (enginehost.StepEscalation, error) {
	return func(ctx context.Context, epic, label, step string) (enginehost.StepEscalation, error) {
		if epic == "" || label == "" {
			return enginehost.StepEscalation{}, nil
		}
		row, err := st.Epic(ctx, epic)
		if errors.Is(err, store.ErrNoEpic) {
			return enginehost.StepEscalation{}, nil
		}
		if err != nil {
			return enginehost.StepEscalation{}, fmt.Errorf("read epic %s for escalation: %w", epic, err)
		}
		i := slices.IndexFunc(row.Tasks, func(task store.ChangeTask) bool { return taskLabel(task.Seq) == label })
		if i < 0 || !offersEscalation(row.Tasks[i], step) {
			return enginehost.StepEscalation{}, nil
		}
		escalation := enginehost.StepEscalation{Offered: true, Rulings: escalationRulings(row)}
		durations, err := readDurations(ctx, st, project, row)
		if err != nil {
			// The monitor is told why the durations are missing, and the escalate verdict still stands without them.
			escalation.Durations = []string{unreadDurations(err)}
		} else {
			escalation.Durations = durationLines(durations)
		}
		return escalation, nil
	}
}

// readDurations returns the measured durations of the project that project names for epic.
func readDurations(
	ctx context.Context, st EscalationStore, project ProjectFunc, epic store.ChangeRow,
) ([]store.MeasuredDuration, error) {
	name, err := project(ctx, epic)
	if err != nil {
		return nil, err
	}
	durations, err := st.MeasuredDurations(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("read measured durations of project %s: %w", name, err)
	}
	return durations, nil
}

// EpicProject returns the ProjectFunc that names an epic's project on the host the epic lives on, which hosts resolves
// by the epic's Host.
func EpicProject(hosts hostexec.Hosts, getenv func(string) string) ProjectFunc {
	return func(ctx context.Context, epic store.ChangeRow) (string, error) {
		host, err := hosts.Host(epic.Host)
		if err != nil {
			return "", fmt.Errorf("host of epic %s: %w", epic.ID, err)
		}
		return projectOn(ctx, host, epic, getenv)
	}
}

// projectOn returns the project of epic's repository on host, which pools.Discover names. A gate is granted under that
// project (gateGrant), so its runs are recorded under it.
func projectOn(
	ctx context.Context, host hostexec.Host, epic store.ChangeRow, getenv func(string) string,
) (string, error) {
	files, err := pools.Discover(ctx, host, epic.Repository, getenv)
	if err != nil {
		return "", fmt.Errorf("project of epic %s: %w", epic.ID, err)
	}
	return files.Project, nil
}

// offersEscalation reports whether the step with id step is offered the escalate verdict for task: it is the current
// build step of an open task in stage implement.
func offersEscalation(task store.ChangeTask, step string) bool {
	return step != "" && task.Status == taskOpen && task.Build.Stage == StageImplement && task.Build.Step == step
}

// escalationRulings returns the rulings the steps of epic are told: each orchestrator decision carried out on an
// escalated request, of any task of the epic, oldest first, one line each with the decision and its reason as the epic
// records it. Each line starts with its task's label, which the decision's text does. The decisions are the epic's
// `T<seq>-request-<n>` decisions whose text marks an escalation (escalatedDecision).
func escalationRulings(epic store.ChangeRow) []string {
	var rulings []string
	for _, decision := range epic.Decisions {
		if !strings.Contains(decision.ID, "-request-") || !escalatedDecision(decision.Text) {
			continue
		}
		rulings = append(rulings, strings.Join(strings.Fields(decision.Text), " "))
	}
	return rulings
}

// durationCommandLimit is the most bytes of one command a measured duration's line gives, and durationsBudget the most
// bytes of measured-duration lines the step monitor or an orchestrator prompt is given. A repository's measured commands
// include each test run and evidence capture any task ran, so they grow without end; the newest that fit are given, and
// one line says how many older ones are not.
const (
	durationCommandLimit = 300
	durationsBudget      = 16 << 10
)

// durationLines returns one line per measured command, newest first: its kind, its argv cut to durationCommandLimit
// bytes and its run time, rounded to the millisecond. It gives the lines that fit in durationsBudget, then, when any are
// left, one line that says how many older commands are not shown. It returns nil when there are no durations.
func durationLines(durations []store.MeasuredDuration) []string {
	if len(durations) == 0 {
		return nil
	}
	lines := make([]string, 0, len(durations))
	size := 0
	for i, d := range durations {
		run := (time.Duration(d.RunUsec) * time.Microsecond).Round(time.Millisecond)
		command := cutBytes(strings.Join(strings.Fields(strings.Join(d.Argv, " ")), " "), durationCommandLimit)
		line := fmt.Sprintf("%s %s ran %s", d.Kind, command, run)
		if size+len(line) > durationsBudget {
			return append(lines, fmt.Sprintf("%d older measured commands are not shown.", len(durations)-i))
		}
		size += len(line)
		lines = append(lines, line)
	}
	return lines
}

// unreadDurations returns the line that says the measured durations could not be read, and why.
func unreadDurations(err error) string {
	return "The measured durations could not be read: " + err.Error()
}
