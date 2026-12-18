package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/roles"
)

// R6's stored pre-native writer and read-only verifier, in a real delivery. Production stores a task's writer and a
// verifier step by role name alone and reads the role file again at every launch, so the pre-native form is the role
// file's: the world rewrites the delivery's implementer and verifier to harness claude on a chatgpt/fixture-<role>
// model, keeping the implementer's writer_guide, and its routing.toml sends both models to native Codex and names no
// writer. The scripted planner's stored task writer therefore selects the writer.
//
// Each writer or verifier turn runs the delivery's own scripts through a call that keeps every command, and records
// what the executable was launched with, the step's checkout around the work and the return. After the release the
// Director reads T1 back through change_get, the owner reads the Change's steps through Epics.Get, and the observer
// resolves the installed files through package roles and reads the writer's commit in its own checkout. nativeRolesRoute
// gives the world its own name and verdict (native_roles_verdict_test.go).

// nativeWorldVerifier is the role the engine starts every verifier step under.
const nativeWorldVerifier = "verifier"

// nativeWorldRouting is the world's routing policy: each participant's pre-native model goes to its own native model,
// and no writer is named.
const nativeWorldRouting = `[models]
"chatgpt/fixture-implementer" = "gpt-fixture-implementer"
"chatgpt/fixture-verifier" = "gpt-fixture-verifier"
`

// nativeWorldCut matches the line change_get ends a page with when the item continues past it.
var nativeWorldCut = regexp.MustCompile(`\n… cut at rune \d+ of \d+; offset (\d+) continues$`)

// nativeWorldRoles are the participants the world stores in the pre-native form.
func nativeWorldRoles() []string { return []string{workflow.Writer, nativeWorldVerifier} }

// nativeWorld is the delivery that carries the case and what its participants returned.
type nativeWorld struct {
	d *delivery

	mu sync.Mutex
	// callers is the step of every participant turn, and commits every commit a writer turn returned, in order.
	callers, commits []string
}

// nativeRolesDelivery is the successful delivery with its writer and verifier stored in the pre-native form.
func nativeRolesDelivery() journeys.Scenario {
	w := &nativeWorld{d: newDelivery()}
	w.d.configure = nativeWorldInstall
	w.d.rt.nativeByModel = map[string]string{
		"gpt-6.3-astra":           w.d.rt.nativeStepRole,
		"gpt-fixture-implementer": workflow.Writer,
		"gpt-fixture-verifier":    nativeWorldVerifier,
	}
	w.d.participant = w.play
	w.d.finish = w.finish
	return w.d.scenario()
}

// nativeWorldInstall rewrites the delivery's role file so the implementer and the verifier each run on
// chatgpt/fixture-<role>, and writes routing.toml beside it. Every other key of the file is left as the delivery wrote
// it. routing.toml may not exist yet.
func nativeWorldInstall() error {
	data, err := os.ReadFile(roleFile)
	if err != nil {
		return err
	}
	text := string(data)
	for _, name := range nativeWorldRoles() {
		stored := `model="fixture-` + name + `"` + "\n"
		if strings.Count(text, stored) != 1 {
			return fmt.Errorf("native roles: the delivery's role file does not give %s fixture-%s once", name, name)
		}
		text = strings.Replace(text, stored, `model="chatgpt/fixture-`+name+`"`+"\n", 1)
	}
	if err := os.WriteFile(roleFile, []byte(text), 0o600); err != nil {
		return err
	}
	return routeWrite(filepath.Join(filepath.Dir(roleFile), "routing.toml"), nativeWorldRouting)
}

// play answers the world's turns: a writer or verifier turn here, every other through the delivery. The Director's
// release turn also reads T1 back.
func (w *nativeWorld) play(ctx context.Context, t *turn) (string, error) {
	if slices.Contains(nativeWorldRoles(), t.role) {
		return w.participate(ctx, t)
	}
	text, err := w.d.standard(ctx, t)
	if err == nil && t.role == "director" &&
		strings.Contains(t.Prompt, `kind="release" id="epic:`+director.ChangeID+`:released"`) {
		err = nativeWorldReadTask(t)
	}
	return text, err
}

// participate answers a writer or verifier turn with the delivery's script for it and records the turn, failed or not:
// its launch, the step's checkout before and after the script, every command the script ran and the return.
func (w *nativeWorld) participate(ctx context.Context, t *turn) (string, error) {
	if t.Policy == nil {
		return "", errors.New("native participant: launch reported no effective policy")
	}
	before, err := nativeWorldTree(t)
	if err != nil {
		return "", err
	}
	ran := &nativeWorldCommands{t: t}
	var raw []byte
	var workErr error
	if t.role == workflow.Writer {
		raw, workErr = workflow.Write(ran.call, project.Fixed)
	} else {
		raw, workErr = verifyPrompt(ctx, ran.call, t.Prompt)
	}
	after, afterErr := nativeWorldTree(t)
	w.keep(t.role, t.Caller, raw)
	if emitErr := routeEmit(t.rec, journeys.Event{
		Source: "peer", Kind: journeys.Protocol, Name: nativeRolesTurnEvent, Phase: "end", Attempt: t.Attempt,
		Harness: t.Harness, Model: t.Model,
	}, nativeRoleTurn{
		Attempt: t.Attempt, Caller: t.Caller, Harness: t.Harness, Model: t.Model, Startup: legacyStartupOf(t.Args),
		Policy: *t.Policy, Before: before, After: after, Commands: ran.ran, Return: raw,
	}); emitErr != nil {
		return "", emitErr
	}
	if err := errors.Join(workErr, afterErr); err != nil {
		return "", err
	}
	t.Structured = raw
	return string(raw), nil
}

// nativeWorldCommands runs a participant script's commands in its step's process and keeps, in order, each argv and
// whether it failed, never its input or output.
type nativeWorldCommands struct {
	t   *turn
	ran []legacyCommand
}

func (c *nativeWorldCommands) call(input []byte, argv ...string) ([]byte, error) {
	out, err := c.t.call(input, argv...)
	c.ran = append(c.ran, legacyCommand{Argv: slices.Clone(argv), Failed: err != nil})
	return out, err
}

// nativeWorldTree reads the step's checkout in its own process: HEAD, and the porcelain status without the optional
// index refresh, so that reading it writes nothing.
func nativeWorldTree(t *turn) (nativeTree, error) {
	head, err := t.run("git", "rev-parse", "HEAD")
	if err != nil {
		return nativeTree{}, fmt.Errorf("native participant: read HEAD: %w", err)
	}
	status, err := t.run("git", "--no-optional-locks", "status", "--porcelain")
	if err != nil {
		return nativeTree{}, fmt.Errorf("native participant: read status: %w", err)
	}
	return nativeTree{Head: strings.TrimSpace(string(head)), Status: strings.TrimRight(string(status), "\n")}, nil
}

// keep records the step a participant turn ran under and, for a writer, the commit its return names.
func (w *nativeWorld) keep(role, caller string, ret []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !slices.Contains(w.callers, caller) {
		w.callers = append(w.callers, caller)
	}
	var named struct {
		Commit string `json:"commit"`
	}
	// A return that names no commit leaves nothing to observe; the verdict judges the return itself.
	if role == workflow.Writer && json.Unmarshal(ret, &named) == nil && named.Commit != "" &&
		!slices.Contains(w.commits, named.Commit) {
		w.commits = append(w.commits, named.Commit)
	}
}

func (w *nativeWorld) seen() (callers, commits []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.callers), slices.Clone(w.commits)
}

// nativeWorldReadTask reads T1 through the Director's own change_get, page by page, and records its stored writer, the
// planner's writer and the revision it builds from.
func nativeWorldReadTask(t *turn) error {
	var text strings.Builder
	offset := 0
	for {
		input, err := json.Marshal(
			map[string]any{"id": director.ChangeID, "part": "task", "task": "T1", "offset": offset},
		)
		if err != nil {
			return err
		}
		out, err := t.call(input, "/bin/orrery", "tool", "change_get")
		if err != nil {
			return err
		}
		// orrery tool ends the tool's text with one newline of its own.
		page := strings.TrimSuffix(string(out), "\n")
		m := nativeWorldCut.FindStringSubmatchIndex(page)
		if m == nil {
			text.WriteString(page)
			break
		}
		text.WriteString(page[:m[0]])
		next, err := strconv.Atoi(page[m[2]:m[3]])
		if err != nil || next <= offset {
			return errors.New("native roles: change_get continues task T1 at no later offset")
		}
		offset = next
	}
	var task enginev1.EpicTask
	if err := protojson.Unmarshal([]byte(text.String()), &task); err != nil {
		return fmt.Errorf("native roles: change_get task T1: %w", err)
	}
	return routeEmit(t.rec,
		journeys.Event{Source: "director", Kind: journeys.Tool, Name: nativeRolesTaskEvent, Phase: "end"},
		nativeTask{
			ID: task.GetId(), Writer: task.GetWriter(), PlannedWriter: task.GetPlannedWriter(), Base: task.GetBase(),
		})
}

// finish waits for the Director's release turn that read T1 back, then for the delivery's own release checks, and then
// records what the delivery left.
func (w *nativeWorld) finish(ctx context.Context, rec journeys.Recorder) error {
	read := false
	ev, err := rec.Await(ctx, func(e journeys.Event) bool {
		if e.Name == nativeRolesTaskEvent {
			read = true
		}
		return e.Name == "turn" && e.Phase == "end" && (e.Outcome == "failed" || read && e.Role == "director")
	})
	if err != nil {
		return err
	}
	if ev.Outcome != "ok" {
		return errors.New("native roles: a model turn failed before the Director read T1 back")
	}
	if err := w.d.rt.verifyDelivery(ctx, rec); err != nil {
		return err
	}
	return w.observe(ctx, rec)
}

// observe records, from outside every participant, the participant steps as the owner's Epics service reports them, the
// installed role file and routing policy as package roles resolves them, and each commit a writer returned as the
// observer's own checkout holds it.
func (w *nativeWorld) observe(ctx context.Context, rec journeys.Recorder) error {
	callers, commits := w.seen()
	steps, err := nativeWorldSteps(ctx, w.d.rt.URL, callers)
	if err != nil {
		return err
	}
	if err := routeEmit(rec, journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: nativeRolesStepsEvent,
		Phase: "end"}, steps); err != nil {
		return err
	}
	resolution, err := nativeWorldResolve()
	if err != nil {
		return err
	}
	if err := routeEmit(rec, journeys.Event{Source: "observer", Kind: journeys.Protocol, Name: nativeRolesResolvedEvent,
		Phase: "end"}, resolution); err != nil {
		return err
	}
	if len(commits) == 0 {
		return errors.New("native roles: no writer returned a commit to observe")
	}
	for _, commit := range commits {
		observed, commitErr := nativeWorldCommit(ctx, w.d.rt.Repo, commit)
		if commitErr != nil {
			return commitErr
		}
		if err := routeEmit(
			rec,
			journeys.Event{Source: "observer", Kind: journeys.Command, Name: nativeRolesCommitEvent,
				Phase: "end"},
			observed,
		); err != nil {
			return err
		}
	}
	return nil
}

// nativeWorldSteps reads the Change through the public Epics service as the registered owner device and returns its
// writer and verifier steps and every step a participant turn ran under, as production stores them.
func nativeWorldSteps(ctx context.Context, url string, callers []string) ([]nativeStep, error) {
	base := &http.Transport{Proxy: nil}
	defer base.CloseIdleConnections()
	client := orreryv1connect.NewEpicsClient(&http.Client{
		Transport:     routeOwner{base: base},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, url)
	resp, err := client.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
	if err != nil {
		return nil, err
	}
	var steps []nativeStep
	for _, step := range resp.Msg.GetSteps() {
		if slices.Contains(nativeWorldRoles(), step.GetAgent()) || slices.Contains(callers, step.GetId()) {
			steps = append(steps, nativeStep{ID: step.GetId(), Agent: step.GetAgent(), ReadOnly: step.GetReadOnly()})
		}
	}
	return steps, nil
}

// nativeWorldResolve reads the installed role file and routing policy through package roles and routes every role.
func nativeWorldResolve() (nativeResolution, error) {
	file, err := roles.ReadFile(roleFile)
	if err != nil {
		return nativeResolution{}, err
	}
	routing, err := roles.ReadRouting(roleFile)
	if err != nil {
		return nativeResolution{}, err
	}
	resolution := nativeResolution{Writer: routing.Writer}
	for _, name := range file.Names() {
		role := file.Roles[name]
		harness, model, routeErr := routing.Route(role.Harness, role.Model)
		if routeErr != nil {
			return nativeResolution{}, fmt.Errorf("native roles: route %s: %w", name, routeErr)
		}
		resolution.Roles = append(resolution.Roles, nativeRole{
			Name: name, Harness: role.Harness, Model: role.Model, WriterGuide: role.WriterGuide,
			Allow: role.Allow, Deny: role.Deny, RoutedHarness: harness, RoutedModel: model,
		})
	}
	return resolution, nil
}

// nativeWorldCommit reads commit in repo, the observer's own checkout: its parent and the files it changes from it.
func nativeWorldCommit(ctx context.Context, repo, commit string) (nativeCommit, error) {
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = repo
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("native roles: git %s: %w", strings.Join(args, " "), err)
		}
		return strings.TrimSpace(string(out)), nil
	}
	parent, err := git("rev-parse", "--verify", commit+"^")
	if err != nil {
		return nativeCommit{}, err
	}
	names, err := git("diff", "--name-only", parent, commit)
	if err != nil {
		return nativeCommit{}, err
	}
	var files []string
	if names != "" {
		files = strings.Split(names, "\n")
	}
	return nativeCommit{Commit: commit, Parent: parent, Files: files}, nil
}
