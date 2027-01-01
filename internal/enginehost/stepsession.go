package enginehost

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/joshsymonds/vada/internal/engine/session"
	"github.com/joshsymonds/vada/internal/hostexec"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/roles"
	"github.com/joshsymonds/vada/internal/store"
)

// StepObserver receives what a step session hands it. Event receives each event the session records, before that
// event's hand-off. Done reports whether a turn's structured return is the step's done value. Return receives a turn's
// end when no background task of the step that runs a model is live (see awaitsTask), whatever shell tasks are, or when
// Done reports that turn's return as done; the step then counts busy until Continue sends its next prompt or the
// session stops. Exited receives the failure reason when the step's process ends on its own. Event, Return and Exited
// run on the step's pump goroutine and must not block. Done runs under the manager's lock, so it must not block or take
// a lock of the observer.
type StepObserver interface {
	Event(event session.Event)
	Done(turn session.TurnEnded) bool
	Return(turn session.TurnEnded)
	Exited(reason string)
}

// StepSession describes one launch: its id, directory, read-only policy, initial prompt, agent name, inline
// definitions, JSON result schema, engine ops written with its row, and the observer of its hand-offs. A nil Observer
// receives nothing. Host is the host the step runs on, and Files is that host's file system, which the step's directory
// is checked through.
type StepSession struct {
	PlacementReason string
	ReadOnly        bool
	ID              string
	Dir             string
	Prompt          string
	Agent           string
	Agents          string
	Schema          string
	Ops             []store.EngineOp
	Observer        StepObserver
	// Host is the Vada name of the host the step runs on, where empty means the controller.
	Host string
	// Files is the file system of the step's host, which the step's directory is checked through. Nil checks the directory
	// on this machine.
	Files hostexec.Files
}

// ErrBadAgent reports a StartStep whose agent is empty or is not 1 to 64 bytes of letters, digits and . _ - [ ] : that
// does not start with -.
var ErrBadAgent = errors.New("step agent must be 1 to 64 letters, digits or . _ - [ ] : and not start with -")

// ErrBadAgents reports a StartStep whose Agents is not a JSON object with an object as each member's definition.
var ErrBadAgents = errors.New("step agents must be a JSON object of agent definitions")

// stepRefusedError is a StartStep error for a step refused before its row was written. Steps.Start returns its error
// without ending the step. Unwrap keeps the error matching its sentinel.
type stepRefusedError struct{ err error }

func (r stepRefusedError) Error() string { return r.err.Error() }

func (r stepRefusedError) Unwrap() error { return r.err }

// StartStep starts the step session step as step describes. It checks step, that its agent is defined and that the
// manager is open, records the row as working with its Ops in one write, starts the role's harness with the result
// schema, then records and sends its prompt. A step runs on the host step.Host names (see resolveHost): an empty name,
// or the controller's own, runs it on the controller. Its process is launched through that host's holderhost.Host, and
// its row stores that host's name. A step whose host is unknown is refused before anything is stored. A step is listed
// as a step, never as a session, and sends no notice. A step refused before anything is stored, for a bad step, an
// unknown host, an agent that is not defined or a closed manager, returns its error and stores nothing. A failure after
// the row is written, a record, spawn or send failure, records the row failed and returns the error. The prompt is
// measured just before sending (see telemetry.Daemon.PromptSent).
func (m *Manager) StartStep(ctx context.Context, step StepSession) error {
	defer m.calls.enter()()
	if err := m.checkStepStart(ctx, step); err != nil {
		return stepRefusedError{err}
	}
	from := m.now()
	sp, err := m.stepSpawn(step)
	m.interval(ctx, step.ID, "context", from, sp, err)
	if err != nil {
		return stepRefusedError{err}
	}
	if err = m.checkOpen(); err != nil {
		return stepRefusedError{err}
	}
	place, err := m.resolveHost(step.Host)
	if err != nil {
		return stepRefusedError{err}
	}
	add := store.EngineAdd{
		PlacementReason: step.PlacementReason,
		ID:              step.ID,
		Dir:             step.Dir,
		State:           string(protocol.StateWorking),
		Kind:            store.KindStep,
		Host:            place.name,
		Harness:         sp.harness,
		Model:           sp.model,
		Effort:          sp.effort,
	}
	// The step's lock is held from the row to the registered process, as start holds it (see start), so a
	// reconcile pass of the host never reads the step's new holder before its process is live.
	lock := m.lockSession(step.ID)
	if err = m.writer.Commit(ctx, step.ID, append([]store.EngineOp{add}, step.Ops...)...); err != nil {
		m.unlockSession(step.ID, lock)
		return fmt.Errorf("record step %s: %w", step.ID, err)
	}
	sp.host, sp.hostName = place.host, place.name
	live, err := m.spawnLive(ctx, step.ID, step.Dir, sp)
	m.unlockSession(step.ID, lock)
	if err != nil {
		recordErr := m.writeFailed(ctx, step.ID, err)
		return fmt.Errorf("start step %s: %w", step.ID, errors.Join(err, recordErr))
	}
	m.mu.Lock()
	m.stepObservers[step.ID] = step.Observer
	m.mu.Unlock()
	writeID, err := newWriteID()
	if err != nil {
		return m.abandonStep(ctx, live, fmt.Errorf("prepare prompt of step %s: %w", step.ID, err))
	}
	prompt := store.EnginePrompt{ID: step.ID, Text: step.Prompt, Sender: store.PromptSenderBrief, WriteID: writeID}
	live.sess.ExpectPrompt(writeID)
	if err = m.writer.Commit(ctx, step.ID, prompt); err != nil {
		live.sess.DropPrompt(writeID)
		return m.abandonStep(ctx, live, fmt.Errorf("record prompt of step %s: %w", step.ID, err))
	}
	m.setTurning(live, true)
	m.metrics.PromptSent(ctx, "", "", int64(len(step.Prompt)))
	if err = live.sess.Prompt(writeID, step.Prompt); err != nil {
		m.setTurning(live, false)
		// The delivery controller cancels its launch context at shutdown. The holder
		// may have applied this recorded write before its acknowledgement was lost.
		// Leave it tracked so reconciliation can check the write ID and read the return.
		if protocol.DeliverySession(step.ID) && ctx.Err() != nil {
			return fmt.Errorf("delivery prompt interrupted: %w", err)
		}
		return m.abandonStep(ctx, live, fmt.Errorf("send prompt of step %s: %w", step.ID, err))
	}
	return nil
}

// Release stops the live session id's process without ending it, as checkIdle stops an idle session: it records nothing,
// its observer is told of no exit, and its row stays as it was. Release waits for the session's pump to end. A later
// Continue resumes the step's session in a new process. A drained step with no live session leaves the drained
// set (see retireLocked). It returns nil for an id with no live session, or a session Close has begun closing.
func (m *Manager) Release(ctx context.Context, id string) error {
	defer m.calls.enter()()
	lock := m.lockSession(id)
	defer m.unlockSession(id, lock)
	m.mu.Lock()
	live := m.sessions[id]
	if live == nil {
		m.dropKeptLocked(id)
	}
	if live == nil || live.closing {
		m.mu.Unlock()
		return nil
	}
	live.idleStopped = true
	delete(m.sessions, id)
	m.beginStopLocked(live)
	m.mu.Unlock()
	stopErr := live.sess.Stop()
	waitErr := m.waitPump(ctx, live)
	if waitErr == nil {
		m.untrackStopped(ctx, live)
	}
	m.endStop(live)
	if err := errors.Join(stopErr, waitErr); err != nil {
		return fmt.Errorf("release session %s: %w", id, err)
	}
	return nil
}

// The last directory check precedes the Step write. Ordinary steps keep
// their queue semantics, as does the launch once the write begins.
func (m *Manager) checkStepStart(ctx context.Context, step StepSession) error {
	name := cmp.Or(step.Host, m.hostName)
	if host := m.hosts[name]; host != nil && protocol.DeliverySession(step.ID) {
		check, cancel := whileServing(ctx, host, name == m.hostName)
		defer cancel()
		err := checkStep(check, step)
		if check.Err() != nil && ctx.Err() == nil {
			return ErrHostUnreachable
		}
		return err
	}
	return checkStep(ctx, step)
}

// checkStep reports whether a step's id, directory, prompt and agent are usable, before anything is stored. The
// directory is stat'ed through step.Files, the file system of the step's host.
func checkStep(ctx context.Context, step StepSession) error {
	if err := checkID(step.ID); err != nil {
		return err
	}
	if err := checkDirOn(ctx, step.Files, step.Dir); err != nil {
		return err
	}
	if step.Prompt == "" {
		return ErrEmptyPrompt
	}
	if step.Agent == "" || checkModel(step.Agent) != nil {
		return ErrBadAgent
	}
	return nil
}

// stepSpawn resolves only the step's selected role. A named role is read on each launch; an inline one
// comes from the original step row. Only Claude uses an agent definition at the process boundary.
func (m *Manager) stepSpawn(step StepSession) (spawnSpec, error) {
	role, err := inlineRole(step.Agents, step.Agent)
	if err != nil {
		return spawnSpec{}, fmt.Errorf("inline agents of step %s: %w", step.ID, err)
	}
	agents := step.Agents
	if role.Harness == "" {
		role, agents, err = m.namedStepRole(step)
		if err != nil {
			return spawnSpec{}, err
		}
	}
	routing, err := roles.LoadRouting(m.getenv)
	if err != nil {
		return spawnSpec{}, fmt.Errorf("step routing: %w", err)
	}
	current, requested := role.Harness, role.Model
	role.Harness, role.Model, err = routeStep(routing, current, role.Model, step.Agents != "")
	if err != nil {
		return spawnSpec{}, fmt.Errorf("step routing: %w", err)
	}
	if role.Harness != current && step.Agents != "" {
		var defs map[string]roles.Inline
		if err = json.Unmarshal([]byte(step.Agents), &defs); err != nil {
			return spawnSpec{}, fmt.Errorf("native step definition: %w", err)
		}
		original := defs[step.Agent]
		role.Prompt, role.Tools, role.DisallowedTools = original.Prompt, original.Tools, original.DisallowedTools
	}
	sp := spawnSpec{
		requestedModel:   requested,
		requestedHarness: current,
		agent:            step.Agent,
		schema:           step.Schema,
		step:             true,
		observer:         step.Observer,
		readOnly:         step.ReadOnly,
		harness:          role.Harness,
		model:            role.Model,
		effort:           role.Effort,
	}
	if roles.Native(role.Harness) {
		sp.appendSystemPrompt, sp.tools, sp.disallowedTools = role.Prompt, role.Tools, role.DisallowedTools
	} else {
		sp.agents = agents
	}
	// Apply after routing, including respawns. Read-only alone allows builds.
	switch protocol.DeliveryRoleHint(step.ID) {
	case "journeys", "scope":
		sp.disallowedTools = append(sp.disallowedTools, "Bash", "Agent", "Task")
		if sp.harness == roles.HarnessClaude {
			sp.disallowedTools = append(sp.disallowedTools, "Read", "Glob", "Grep")
			sp.tools = []string{"StructuredOutput", "ToolSearch"}
		}
	case "deliberation", "revision", "mapping", "arbitration",
		"discovery",
		"materiality",
		"verification",
		"convergence",
		"assessment",
		"decision",
		"closure",
		"Reviewer",
		"Specialist",
		"experiment":
		sp.disallowedTools = append(sp.disallowedTools, "Bash", "Agent", "Task")
		if sp.harness == roles.HarnessClaude {
			sp.tools = []string{"Read", "Glob", "Grep", "StructuredOutput", "ToolSearch"}
		}
	}
	return sp, nil
}

func (m *Manager) namedStepRole(step StepSession) (roles.Inline, string, error) {
	role, err := roles.Get(m.getenv, step.Agent)
	if err != nil {
		if !errors.Is(err, roles.ErrNoRole) {
			err = fmt.Errorf("%w: %w", roles.ErrNoRole, err)
		}
		return roles.Inline{}, "", fmt.Errorf("role %q of step %s: %w", step.Agent, step.ID, err)
	}
	var agents string
	if role.Harness == roles.HarnessClaude {
		_, agents, err = session.StepAgents(role, step.Schema != "")
		if err != nil {
			return roles.Inline{}, "", fmt.Errorf("render role of step %s: %w", step.ID, err)
		}
	}
	return role.Inline(), agents, nil
}

// inlineRole checks every definition and returns the zero value if the step needs a named role.
// Unmarked definitions are Claude's original --agents JSON; preserve those byte for byte.
func inlineRole(agents, agent string) (roles.Inline, error) {
	if agents == "" {
		return roles.Inline{}, nil
	}
	var defs map[string]map[string]json.RawMessage
	if err := json.Unmarshal([]byte(agents), &defs); err != nil || defs == nil {
		return roles.Inline{}, fmt.Errorf("%w: expected an object of definitions", ErrBadAgents)
	}
	for name, def := range defs {
		if def == nil {
			return roles.Inline{}, fmt.Errorf("%w: agent %q is not a JSON object", ErrBadAgents, name)
		}
	}
	fields, found := defs[agent]
	if !found || agent == "web-fetch" {
		return roles.Inline{}, nil
	}
	return decodeInlineRole(agent, fields)
}

func decodeInlineRole(agent string, fields map[string]json.RawMessage) (roles.Inline, error) {
	var role roles.Inline
	if value, set := fields["harness"]; !set {
		role.Harness = roles.HarnessClaude
	} else if err := json.Unmarshal(value, &role.Harness); err != nil {
		return roles.Inline{}, fmt.Errorf("%w: agent %q harness must be a string", ErrBadAgents, agent)
	}
	if err := roles.CheckHarness(role.Harness); err != nil {
		return roles.Inline{}, fmt.Errorf("%w: agent %q harness %q: %w", ErrBadAgents, agent, role.Harness, err)
	}
	targets := map[string]any{"model": &role.Model, "effort": &role.Effort}
	if roles.Native(role.Harness) {
		targets["prompt"] = &role.Prompt
		targets["tools"] = &role.Tools
		targets["disallowedTools"] = &role.DisallowedTools
	}
	for key, target := range targets {
		if value, set := fields[key]; set && (string(value) == "null" || json.Unmarshal(value, target) != nil) {
			return roles.Inline{}, fmt.Errorf("%w: agent %q invalid %s", ErrBadAgents, agent, key)
		}
	}
	return role, nil
}

// claimRespawn takes the step id out of the drained set for its respawn (see retireLocked). It refuses when the manager is
// closed, and then leaves id where it was.
func (m *Manager) claimRespawn(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errManagerClosed
	}
	delete(m.kept, id)
	return nil
}

// abandonStep stops the step live, whose start failed with cause, and records it failed with cause and any stop error as
// its reason. It sends no notice. It returns cause with the errors the stop, the wait and the record hit. A step whose
// process exited already keeps the state its exit recorded.
func (m *Manager) abandonStep(ctx context.Context, live *liveSession, cause error) error {
	stopErr := live.sess.Stop()
	if err := m.waitPump(ctx, live); err != nil {
		return errors.Join(cause, stopErr, err)
	}
	if live.exited {
		return errors.Join(cause, stopErr)
	}
	recordErr := m.writeFailed(ctx, live.id, errors.Join(cause, stopErr))
	return errors.Join(cause, stopErr, recordErr)
}
