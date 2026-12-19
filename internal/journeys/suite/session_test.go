package suite

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/device"
)

// Both worlds intentionally claim the same session, device, repository and
// listener. Different replies and edits make any cross-talk observable.
const sessionID = "0123456789abcdef0123456789abcdef"

func session(harness string) journeys.Scenario {
	rt := new(runtime)
	prompt := "Write a greeting from " + harness
	return journeys.Scenario{
		Name:  "runtime-" + harness,
		Smoke: harness == "claude", Groups: []string{"runtime", "timing"},
		Required: []string{
			"work-budget",
			"registered",
			"exact-prompt",
			"scoped-tool",
			"reply",
			"git-before",
			"git-after",
		},
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			return rt.start(ctx, rec, func(_ context.Context, t *turn) (string, error) {
				if t.Caller != sessionID || t.Harness != harness || !strings.Contains(t.Prompt, prompt) {
					return "", errors.New("unexpected turn")
				}
				start := rec.Emit(
					journeys.Event{Source: "peer", Kind: journeys.Tool, Name: "step-list", Phase: "start"},
				)
				out, err := t.run("/bin/orrery", "tool", "step_list")
				if err != nil {
					return "", err
				}
				rec.Emit(
					journeys.Event{
						Source: "peer",
						Kind:   journeys.Tool,
						Cause:  start.ID,
						Name:   "step-list",
						Phase:  "end",
						Data:   out,
					},
				)
				if _, err := t.call([]byte("Hello "+harness+"\n"), "tee", "greeting"); err != nil {
					return "", err
				}
				if _, err := t.run("git", "add", "greeting"); err != nil {
					return "", err
				}
				if _, err := t.run("git", "commit", "-m", "Add a greeting"); err != nil {
					return "", err
				}

				return "Written by " + harness, nil
			})
		},
		Actor: func(ctx context.Context, rec journeys.Recorder) error {
			git := func(name string, args ...string) error {
				cmd := exec.CommandContext(ctx, "git", args...)
				cmd.Dir = rt.Repo
				out, err := cmd.Output()
				if err == nil {
					rec.Emit(
						journeys.Event{Source: "observer", Kind: journeys.Command, Name: name, Phase: "end", Data: out},
					)
				}
				return err
			}
			if err := git("before", "ls-tree", "HEAD", "--", "greeting"); err != nil {
				return err
			}
			rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "start", Phase: "start"})
			resp, err := rt.client.Control.Start(
				ctx,
				connect.NewRequest(
					&v1.StartRequest{
						Id:      sessionID,
						Dir:     rt.Repo,
						Harness: harness,
						Model:   "fixture-" + harness,
						Prompt:  prompt,
					},
				),
			)
			if err != nil {
				return err
			}
			if resp.Msg.GetId() != sessionID {
				return errors.New("wrong session")
			}
			rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "start", Phase: "end"})
			rt.client.Close()
			rt.client, err = device.New(rt.URL, "journey-device")
			if err != nil {
				return err
			}
			if err := watch(ctx, rt.client, rec); err != nil {
				return err
			}
			for _, role := range []string{"title", "headline", "closure"} {
				if _, waitErr := rec.Await(
					ctx,
					func(e journeys.Event) bool { return e.Role == role && e.Name == "metadata" && e.Phase == "end" },
				); waitErr != nil {
					return waitErr
				}
			}
			return git("after", "show", "HEAD:greeting")
		},
		Verdict: func(events []journeys.Event) []journeys.Check { return sessionChecks(events, harness, prompt) },
		Cleanup: rt.close,
	}
}

const metadataCheck = "session-metadata"

type sessionRow struct {
	ID, Label, Headline, Summary string
}

// ListHeadless exposes the stored headline and conversation summary. The
// conversation stream carries the title but omits these two fields.
func readSessionMetadata(ctx context.Context, client *device.Client, rec journeys.Recorder, id string) error {
	list, err := client.Sessions.ListHeadless(ctx, connect.NewRequest(&v1.ListHeadlessRequest{}))
	if err != nil {
		return err
	}
	for _, s := range list.Msg.GetSessions() {
		if s.GetId() == id {
			rec.Emit(metadataEvent(sessionRow{s.GetId(), s.GetLabel(), s.GetHeadline(), s.GetConversationSummary()}))
		}
	}
	return nil
}

func metadataEvent(row sessionRow) journeys.Event {
	data, err := json.Marshal(row)
	if err != nil {
		panic(err)
	}
	return journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: metadataCheck, Phase: "end", Data: data}
}

// Each fixture reads its first headline before the next reply can replace it.
func firstReplyRow(id, label, reply string) journeys.Event {
	return metadataEvent(sessionRow{id, label, reply, reply})
}

// Count starts even when a process receives no prompt. The title and
// headline must come from the conversation itself.
func checkSessionMetadata(events []journeys.Event, id, title, reply string) journeys.Check {
	check := journeys.Check{Name: metadataCheck}
	var rows []sessionRow
	for _, e := range events {
		if e.Source == "peer" && e.Phase == "start" && (e.Kind == journeys.Process || e.Kind == journeys.Prompt) &&
			(e.Role == "title" || e.Role == "headline") {
			return check
		}
		if e.Source == "owner" && e.Kind == journeys.Protocol && e.Name == metadataCheck && e.Phase == "end" {
			var row sessionRow
			if json.Unmarshal(e.Data, &row) != nil {
				return check
			}
			rows = append(rows, row)
		}
	}
	check.Pass = len(rows) == 1 && rows[0] == (sessionRow{id, title, reply, reply})
	return check
}

func watch(ctx context.Context, c *device.Client, rec journeys.Recorder) error {
	stream, err := c.Sessions.WatchConversation(
		ctx,
		connect.NewRequest(&v1.SessionsWatchConversationRequest{Id: sessionID}),
	)
	if err != nil {
		return err
	}
	defer stream.Close()
	for stream.Receive() {
		msg := stream.Msg()
		if msg.GetTranscript() != sessionID {
			return errors.New("unexpected transcript")
		}
		switch msg.GetState().GetSession().GetState() {
		case "failed", "interrupted":
			rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "session", Outcome: "failed"})
			return errors.New("session failed before reply")
		}
		seen := false
		for _, item := range msg.GetItems() {
			if item.GetKind() == "reply" {
				rec.Emit(
					journeys.Event{
						Source: "owner",
						Kind:   journeys.Protocol,
						Name:   "reply",
						Phase:  "end",
						Data:   []byte(item.GetText()),
					},
				)
				seen = true
			}
		}
		if seen {
			return nil
		}
	}
	return errors.Join(stream.Err(), errors.New("stream ended before reply"))
}

func sessionChecks(events []journeys.Event, harness, prompt string) []journeys.Check {
	unique := func(name, phase string, match func(journeys.Event) bool) bool {
		count := 0
		for _, e := range events {
			if e.Name == name && e.Phase == phase {
				if match != nil && !match(e) {
					return false
				}
				count++
			}
		}
		return count == 1
	}
	got := func(name, want string) bool {
		return unique(name, "end", func(e journeys.Event) bool { return string(e.Data) == want })
	}
	return []journeys.Check{
		{Name: "work-budget", Pass: runtimeBudget(events, harness)},
		{Name: "registered", Pass: unique("register", "end", nil) && unique("start", "end", nil)},
		{Name: "exact-prompt", Pass: unique("turn", "start", func(e journeys.Event) bool {
			return e.Harness == harness && e.Bytes > 0 && strings.Count(string(e.Data), prompt) == 1
		}) && unique("turn", "end", nil)},
		{
			Name: "scoped-tool",
			Pass: unique("step-list", "start", nil) && got("step-list", "This session started no steps.\n"),
		},
		{Name: "reply", Pass: got("reply", "Written by "+harness)},
		{Name: "git-before", Pass: got("before", "")},
		{Name: "git-after", Pass: got("after", "Hello "+harness+"\n")},
	}
}

// An unprompted launch counts even if it exits before the driver sends input.
func TestRuntimeBudgetRejectsAdditionalWork(t *testing.T) {
	t.Parallel()
	events := append(make([]journeys.Event, 0, 12), []journeys.Event{
		{
			Source:  "peer",
			Kind:    journeys.Process,
			Name:    "model",
			Phase:   "start",
			Harness: "codex",
			Role:    "director",
			Attempt: "one",
		},
		{
			Source:  "peer",
			Kind:    journeys.Prompt,
			Name:    "turn",
			Phase:   "start",
			Harness: "codex",
			Role:    "director",
			Attempt: "one",
		},
	}...)
	for _, role := range []string{"title", "headline", "closure"} {
		e := journeys.Event{
			Source:  "peer",
			Kind:    journeys.Process,
			Name:    "model",
			Phase:   "start",
			Harness: "claude",
			Role:    role,
			Attempt: role,
		}
		events = append(events, e)
		e.Kind, e.Name, e.Bytes = journeys.Prompt, "metadata", 10
		events = append(events, e)
	}
	for _, label := range []string{"orrery", "tee", "git", "git"} {
		events = append(
			events,
			journeys.Event{Kind: journeys.Command, Source: "peer", Name: label, Phase: "start", Attempt: "one"},
		)
	}
	if !runtimeBudget(events, "codex") {
		t.Fatal("expected runtime trace rejected")
	}
	for _, extra := range []journeys.Event{events[0], events[1], events[2], {Kind: journeys.Ruling}, {Kind: journeys.Intervention}, {Kind: journeys.Proof}} {
		if runtimeBudget(append(events, extra), "codex") {
			t.Errorf("missed extra %s", extra.Kind)
		}
	}
	if runtimeBudget(events, "claude") || runtimeBudget(events[:len(events)-1], "codex") {
		t.Error("wrong harness or incomplete work passed")
	}
}
