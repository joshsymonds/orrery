package store

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

// stagedCluster is a private cluster provision.sh or cutover.sh staged, with a locator a store opens it through.
type stagedCluster struct {
	data, socket, locator string
	// digest is the schema digest provision.sh recorded in a predecessor.
	digest string
}

func pgRun(t *testing.T, name string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "PG") })
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func mustPgRun(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := pgRun(t, name, args...); err != nil {
		t.Fatalf("%s %q: %v: %s", name, args, err, out)
	}
}

func stagedAt(t *testing.T, stage string) stagedCluster {
	t.Helper()
	c := stagedCluster{data: filepath.Join(stage, "pgdata"), socket: stage, locator: filepath.Join(stage, "orrery.db")}
	raw, err := json.Marshal(DatabaseLocation{
		Socket: c.socket, Database: "orrery", Reader: "orrery_reader", Writer: "orrery_writer",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(c.locator+".postgres", raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return c
}

// while runs fn with the cluster's server up, and stops it cleanly before returning.
func (c stagedCluster) while(t *testing.T, fn func()) {
	t.Helper()
	mustPgRun(t, "pg_ctl", "-D", c.data, "-w", "-o", "-k "+c.socket, "-l", filepath.Join(c.socket, "log"), "start")
	defer mustPgRun(t, "pg_ctl", "-D", c.data, "-w", "-m", "fast", "stop")
	fn()
}

func (c stagedCluster) setDigest(t *testing.T, digest string) {
	t.Helper()
	mustPgRun(t, "psql", "-Xq", "-v", "ON_ERROR_STOP=1", "-h", c.socket, "-U", "orrery_owner", "-d", "orrery",
		"-c", "UPDATE orrery_internal.controller_schema SET digest = '"+digest+"' WHERE singleton")
}

func readSchema(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("postgres", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// without removes the one block of text that starts with first and ends with last.
func without(t *testing.T, text, first, last string) string {
	t.Helper()
	before, rest, found := strings.Cut(text, first)
	_, after, ended := strings.Cut(rest, last)
	if !found || !ended {
		t.Fatalf("schema has no block from %q to %q", first, last)
	}
	return before + after
}

func schemaDigestOf(baseline, changes string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(baseline+"\x00"+changes)))
}

// predecessor stages a cluster with the schema of the release before deliveries, whose baseline edit changes further.
func predecessor(t *testing.T, root, name string, edit func(baseline string) string) stagedCluster {
	t.Helper()
	baseline := without(t, readSchema(t, "baseline.sql"), "-- One row per Design.", "WHERE NOT closed;\n")
	changes := without(t, readSchema(t, "changes.sql"), "-- A Design's record", "orrery_internal.guard_delivery();\n\n")
	if edit != nil {
		baseline = edit(baseline)
	}
	return stageSchema(t, root, name, baseline, changes)
}

func stageSchema(t *testing.T, root, name, baseline, changes string) stagedCluster {
	t.Helper()
	sources := filepath.Join(root, name+"-sql")
	if err := os.Mkdir(sources, 0o700); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{
		"baseline.sql": baseline, "changes.sql": changes,
		"roles.sql": readSchema(t, "roles.sql"), "provision.sh": readSchema(t, "provision.sh"),
	} {
		if err := os.WriteFile(filepath.Join(sources, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stage := filepath.Join(root, name)
	mustPgRun(t, "bash", filepath.Join(sources, "provision.sh"), stage)
	c := stagedAt(t, stage)
	c.digest = schemaDigestOf(baseline, changes)
	t.Logf("predecessor schema digest %s", c.digest)
	return c
}

// seedSurvivors writes a conversation with an unanswered prompt, a running step, a step whose caller has not read its
// end, and the queued work beside them, through the writer role a controller uses.
func seedSurvivors(t *testing.T, c stagedCluster) {
	t.Helper()
	ctx, now := t.Context(), engineNowAt()
	s, err := Open(ctx, c.locator)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	running, ended := stepAddOf("running"), stepAddOf("ended")
	running.Caller.Session, ended.Caller.Session = "conversation", "conversation"
	prompt := EnginePrompt{ID: "conversation", Text: "tab\tnewline\nslash \\", Sender: PromptSenderOwner, WriteID: "w1"}
	unanswered := EnginePrompt{ID: "conversation", Text: "unanswered", Sender: PromptSenderOwner, WriteID: "w2"}
	if err = s.ApplyEngine(ctx, []EngineOp{
		EngineAdd{ID: "conversation", Dir: "/workspace", Harness: "codex"},
		EngineLaunch{ID: "conversation", Model: "model", Effort: "high"},
		EngineSet{ID: "conversation", Changes: EngineChanges{NativeThread: strOf("thread"), State: strOf("working")}},
		prompt,
		EngineBlock{ID: "conversation", Kind: "text", Role: "assistant", MessageID: "m1", Text: "reply"},
		EngineTurnEnded{ID: "conversation", Subtype: "success", Result: "reply", Answered: []string{"w1"}},
		unanswered,
		EngineAdd{ID: "running", Kind: KindStep, Harness: "claude"}, running,
		EngineLaunch{ID: "running", Model: "step-model"},
		EngineAdd{ID: "ended", Kind: KindStep, Harness: "claude"}, ended,
		StepReturn{
			ID: "ended", Result: `{"status":"done","summary":"finished"}`,
			Checks: []StepCheck{{Round: 1, Name: "schema", OK: true}},
		},
	}, now); err != nil {
		t.Fatal(err)
	}
	// Seed the predecessor's whole-second end. Its schema predates the
	// scheduling records that a current StepEnd writes alongside this row.
	pgtest.Exec(t, s.db.DB, "UPDATE steps SET end_value='done', status='done', ended=$1 WHERE id='ended'", now.Unix())
	if _, _, err = s.CreateCronJob(ctx, CronJob{
		ID: "job", Session: "conversation", ToolUseID: "tool", Cron: "0 9 * * *", Prompt: "wake", Created: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.StoreClientMessage(ctx, ClientMessage{
		ID: "message", Device: "phone", DeviceSeq: 1, Kind: "say", Target: "session:conversation",
		Body: []byte{0x00, 0xff}, Received: now.Unix(), State: "sent", StateAt: now.Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	device, err := s.RegisterDevice(ctx, "phone", "owner", "android", "Phone", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.QueueDeviceItem(ctx, device.ID, "alert", "a1", now); err != nil {
		t.Fatal(err)
	}
}

// survivors is what a restarted controller reads to resume conversations and steps.
type survivors struct {
	Sessions      []EngineRow
	Open          []StepRow
	Ended         StepRow
	Pending       []PendingEvent
	Conversations []EngineHistory
	Unanswered    int
	Cron          []CronJob
	Messages      []ClientMessage
	Device        []DeviceItem
}

func readSurvivors(t *testing.T, c stagedCluster) survivors {
	t.Helper()
	ctx := t.Context()
	s, err := Open(ctx, c.locator)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	reader := NewReader(c.locator)
	var got survivors
	var errs [9]error
	got.Sessions, errs[0] = s.EngineSessions(ctx)
	got.Open, errs[1] = s.OpenSteps(ctx)
	got.Ended, errs[2] = s.Step(ctx, "ended")
	got.Pending, errs[3] = reader.PendingCallerEvents(ctx, "conversation")
	got.Unanswered, errs[4] = s.HolderPromptsUnanswered(ctx, "conversation", nil)
	got.Cron, errs[5] = s.AllCronJobs(ctx)
	got.Messages, errs[6] = s.PendingClientMessages(ctx)
	got.Device, errs[7] = s.DeviceItems(ctx, "phone", 0, 10)
	for _, row := range got.Sessions {
		history, historyErr := reader.EngineHistory(ctx, row.ID, 0, 100)
		errs[8] = errors.Join(errs[8], historyErr)
		got.Conversations = append(got.Conversations, history)
	}
	if err = errors.Join(errs[:]...); err != nil {
		t.Fatal(err)
	}
	if len(got.Sessions) != 3 || len(got.Open) != 1 || len(got.Pending) != 1 || got.Unanswered != 1 ||
		len(got.Cron) != 1 || len(got.Messages) != 1 || len(got.Device) != 1 {
		t.Fatalf("incomplete survivors: %+v", got)
	}
	return got
}

// treeDigest covers the name, mode and content of every file under dir.
func treeDigest(t *testing.T, dir string) string {
	t.Helper()
	sum := sha256.New()
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		_, _ = io.WriteString(sum, path+info.Mode().String())
		if !entry.Type().IsRegular() {
			return nil
		}
		content, err := os.ReadFile(path)
		_, _ = sum.Write(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sum.Sum(nil))
}

// socketRoot is a directory whose sockets fit in a socket address whatever TMPDIR is. It uses the scratch filesystem the
// other test clusters use.
func socketRoot(t *testing.T) string {
	t.Helper()
	parent := cmp.Or(os.Getenv("ORRERY_TEST_PG_TMPDIR"), "/tmp")
	root, err := os.MkdirTemp(parent, "orrery-cutover-") //nolint:usetesting // t.TempDir can exceed a socket address.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	return root
}

func TestCutoverKeepsConversationsAndSteps(t *testing.T) {
	t.Parallel()
	root := socketRoot(t)
	old := predecessor(t, root, "old", nil)
	var before survivors
	old.while(t, func() {
		// This binary writes the fixture, so the predecessor carries its digest only while seeding.
		old.setDigest(t, schemaDigestOf(readSchema(t, "baseline.sql"), readSchema(t, "changes.sql")))
		seedSurvivors(t, old)
		before = readSurvivors(t, old)
		old.setDigest(t, old.digest)
		if s, err := Open(t.Context(), old.locator); !errors.Is(err, ErrTooNew) {
			t.Fatalf("this binary opened the predecessor's schema: %v, %v", s, err)
		}
	})
	source := treeDigest(t, old.data)

	stage := filepath.Join(root, "new")
	mustPgRun(t, "bash", "postgres/cutover.sh", old.data, stage)
	if treeDigest(t, old.data) != source {
		t.Error("the cutover changed its source, which is the way back")
	}
	if _, err := os.Stat(filepath.Join(stage, "verified")); err != nil {
		t.Errorf("completed cutover has no marker: %v", err)
	}
	current := stagedAt(t, stage)
	current.while(t, func() {
		if after := readSurvivors(t, current); !reflect.DeepEqual(after, before) {
			t.Errorf("after the cutover:\n%+v\nwant\n%+v", after, before)
		}
		resumeAfterCutover(t, current, before)
	})
}

// resumeAfterCutover carries the copied conversation and step on, then starts a Design beside them.
func resumeAfterCutover(t *testing.T, c stagedCluster, before survivors) {
	t.Helper()
	ctx, now := t.Context(), engineNowAt().Add(time.Minute)
	s, err := Open(ctx, c.locator)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	newest := int64(0)
	for _, history := range before.Conversations {
		for _, event := range history.Events {
			newest = max(newest, event.Seq)
		}
	}
	if err = s.ApplyEngine(ctx, []EngineOp{
		EngineTurnEnded{ID: "conversation", Subtype: "success", Result: "resumed", Answered: []string{"w2"}},
		StepEnd{ID: "running", End: "done", Status: "done"},
	}, now); err != nil {
		t.Fatal(err)
	}
	// A client that stored the last cursor sees only what followed it.
	next, err := NewReader(c.locator).EngineHistory(ctx, "conversation", newest, 100)
	if err != nil || len(next.Events) == 0 || next.Events[0].Seq != newest+1 {
		t.Errorf("events after cursor %d = %+v, %v; want the next one", newest, next.Events, err)
	}
	pending, err := NewReader(c.locator).PendingCallerEvents(ctx, "conversation")
	if err != nil || len(pending) != 2 {
		t.Errorf("pending caller events = %+v, %v; want both ended steps", pending, err)
	}
	item, err := s.QueueDeviceItem(ctx, "phone", "alert", "a2", now)
	if err != nil || item != before.Device[0].Seq+1 {
		t.Errorf("next device item = %d, %v; want %d", item, err, before.Device[0].Seq+1)
	}
	checkOpenDeliveries(t, s)
	design := DeliveryRecord{ID: "design", Version: 1, Data: []byte("agreed")}
	saveDelivery(t, s, design)
	design.Version, design.Closed = 2, true
	saveDelivery(t, s, design)
	checkDelivery(t, s, design)
}

func TestCutoverRefusals(t *testing.T) {
	t.Parallel()
	root := socketRoot(t)
	refuse := func(name, want, source, stage string) {
		t.Helper()
		out, err := pgRun(t, "bash", "postgres/cutover.sh", source, stage)
		if err == nil || !strings.Contains(out, want) {
			t.Errorf("%s: %v, %s; want a refusal naming %q", name, err, out, want)
		}
		if _, statErr := os.Stat(filepath.Join(stage, "verified")); !errors.Is(statErr, fs.ErrNotExist) {
			t.Errorf("%s: a refused cutover is marked verified: %v", name, statErr)
		}
	}
	const column = "    prompt_bytes BIGINT NOT NULL DEFAULT 0,\n"
	extra := predecessor(t, root, "extra", func(baseline string) string {
		return strings.Replace(baseline, column, column+"    retired TEXT NOT NULL DEFAULT '',\n", 1)
	})
	refuse("source column without a destination", "public.steps.retired", extra.data, filepath.Join(root, "extra-new"))
	refuse("existing target", "Usage", extra.data, extra.data)
	extra.while(t, func() { refuse("running source", "stop", extra.data, filepath.Join(root, "running")) })

	missing := predecessor(t, root, "missing", func(baseline string) string {
		return strings.Replace(baseline, column, "", 1)
	})
	refuse("new column without a value", "public.steps.prompt_bytes", missing.data, filepath.Join(root, "missing-new"))

	current := filepath.Join(root, "current")
	mustPgRun(t, "bash", "postgres/provision.sh", current)
	refuse("source on this schema", "already", filepath.Join(current, "pgdata"), filepath.Join(root, "again"))
}

// The scheduling upgrade preserves delivery receipts as well as active
// conversations. Rehearse writing a role turn and restarting on the new side.
func TestSchedulingCutoverKeepsRolesAndReceipts(t *testing.T) {
	t.Parallel()
	root := socketRoot(t)

	baseline, changes := readSchema(t, "baseline.sql"), readSchema(t, "changes.sql")
	// Use a read-only projection for the fixture's current reader. The
	// source has neither the placement reasons table nor the fleet ledger.
	previous := without(t, baseline, "-- The actual placement outlives", "CREATE VIEW placed_sessions AS\n")
	previous = strings.Replace(
		previous,
		"SELECT sessions.*, CAST(COALESCE(r.reason, '') AS TEXT) AS placement_reason\nFROM sessions LEFT JOIN session_placement_reasons r ON r.session_id = sessions.id",
		"CREATE VIEW placed_sessions AS SELECT sessions.*, ''::text AS placement_reason FROM sessions",
		1,
	)
	prior := stageSchema(
		t,
		root,
		"previous",
		without(t, previous, "-- One row per record the whole fleet shares", ");\n"),
		changes,
	)
	var before survivors
	receipt := DeliveryRecord{ID: "project", Version: 1, Data: []byte("snapshot")}
	prior.while(t, func() {
		prior.setDigest(t, schemaDigestOf(baseline, changes))
		seedSurvivors(t, prior)
		before = readSurvivors(t, prior)
		s, err := Open(t.Context(), prior.locator)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.SaveDeliveryVersion(t.Context(), receipt, []byte("release receipt"), nil); err != nil {
			t.Fatal(err)
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
		prior.setDigest(t, prior.digest)
	})
	original := treeDigest(t, prior.data)
	stage := filepath.Join(root, "current")
	mustPgRun(t, "bash", "postgres/cutover.sh", prior.data, stage)
	if _, err := os.Stat(filepath.Join(stage, "verified")); err != nil {
		t.Fatal(err)
	}
	current := stagedAt(t, stage)
	current.while(t, func() {
		if got := readSurvivors(t, current); !reflect.DeepEqual(before, got) {
			t.Fatal("lost conversation, queued prompt, active step or receipt at cutover", got)
		}
		s, err := Open(t.Context(), current.locator)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if err = s.WriteFleetParts(t.Context(), 1, []byte("active"), []byte("settled")); err != nil {
			t.Fatal(err)
		}
		if err = s.ApplyEngine(t.Context(), []EngineOp{
			EngineAdd{ID: "role", Kind: KindService, State: "working"},
			EnginePrompt{ID: "role", OwnerVerified: true, Sender: PromptSenderOwner, PromptID: "turn", Text: "Why?"},
			ServiceReply{ID: "role", Message: "turn", Text: "Held", References: "project/hold"},
		}, time.Now()); err != nil {
			t.Fatal(err)
		}
	})
	current.while(t, func() {
		s, err := Open(t.Context(), current.locator)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		checkDelivery(t, s, receipt)
		history, err := s.DeliveryHistory(t.Context(), receipt.ID, 1)
		if err != nil || len(history) != 1 || string(history[0]) != "release receipt" {
			t.Fatal(history, err)
		}
		a, b, active, settled, err := s.FleetParts(t.Context(), 0, 0)
		if err != nil || a != 1 || b != 1 || string(active) != "active" || string(settled) != "settled" {
			t.Fatal(a, b, err)
		}
		turns, err := s.ServiceTurns(t.Context(), "role")
		want := []ServiceTurn{{ID: "turn", Owner: "Why?", Reply: "Held", References: "project/hold"}}
		if err != nil || !slices.Equal(turns, want) {
			t.Fatalf("recovered turns = %+v, err = %v, want %+v", turns, err, want)
		}
		if got := readSurvivors(t, current); !reflect.DeepEqual(before, got) {
			t.Fatal("new service history changed holder recovery", got)
		}
	})
	if treeDigest(t, prior.data) != original {
		t.Fatal("upgrade mutated rollback source")
	}
}
