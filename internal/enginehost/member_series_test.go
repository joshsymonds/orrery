package enginehost

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

const localSeriesAnswer = `{"status":"done","decisions":[{"rows":[1],"choice":"local_series","place":1,"seconds":180,"reason":"focused test and build"}]}`

func TestMemberSeriesAnswer(t *testing.T) {
	offers := (&memberLab{}).MemberOffers()
	offers[0].Kind = grants.KindCommand
	if _, err := readMembers(offers, []byte(localSeriesAnswer)); err == nil {
		t.Fatal("series without a declaration")
	}
	offers[0].LimitSeconds = 60
	offers[0].Series = [][]string{{"test", "first"}, {"build", "pkg"}}
	var start StepStart
	if err := memberStep(&start, FleetWardenPromptInput{Members: offers}); err != nil {
		t.Fatal(err)
	}
	if err := validateReturn(start.Schema, []byte(localSeriesAnswer)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(start.Prompt, "local_series") || !strings.Contains(start.Prompt, "pkg") ||
		len(start.ReturnCheck(t.Context(), []byte(localSeriesAnswer))) != 0 {
		t.Fatal("Warden cannot judge a complete proposal")
	}
	for _, bad := range []string{
		strings.Replace(localSeriesAnswer, "180", "0", 1),
		strings.Replace(localSeriesAnswer, "180", "-5", 1),
		strings.Replace(localSeriesAnswer, "180", "10000000000", 1),
		strings.Replace(localSeriesAnswer, "[1]", "[1,2]", 1),
	} {
		if _, err := readMembers(offers, []byte(bad)); err == nil {
			t.Fatal("accepted invalid series", bad)
		}
	}
	offers[0].Places[0].Runner = "remote"
	if _, err := readMembers(offers, []byte(localSeriesAnswer)); err == nil {
		t.Fatal("allowed runner")
	}
	offers[0].Places[0].Runner = ""
	long := strings.Repeat("x", 2*judgeFieldBytes)
	offers[0].Series = [][]string{{"test", long}, {"bash", "-c", "a && b > f"}}
	text, _, err := memberIndex(offers)
	if err != nil || !strings.Contains(text, "a && b > f") || !strings.Contains(text, long) ||
		!visibleSeries(offers[0]) {
		t.Fatal("exact unmasked command missing")
	}
	for _, args := range [][]string{{"test", "--token", "private-value"}, {"test", "abc\u202e"}, {"test", strings.Repeat("x", judgeBodyBytes)}} {
		offers[0].Series = [][]string{{"test", "first"}, args}
		rows, _, err := memberIndex(offers)
		if err != nil || strings.Contains(rows, "private-value") || len(offers[0].Series) != 0 ||
			len(offers[0].Places) != 1 {
			t.Fatal("unsafe plan leaked or blocked individual review")
		}
		if _, err := readMembers(offers, []byte(localSeriesAnswer)); err == nil {
			t.Fatal("approved hidden series")
		}
	}
}

func TestCommandPlanIsolation(t *testing.T) {
	proof := []string{"orrery", "task-check", "e", "gate", "commit"}
	value, err := protocol.EncodeRelated([][]string{proof})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = readCommandPlan(store.StepRow{}, []string{"test"}, []string{value}); err == nil {
		t.Fatal("accepted proof as future development work")
	}
	value, err = protocol.EncodeRelated([][]string{{"test", "green"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = readCommandPlan(store.StepRow{}, proof, []string{value}); err == nil {
		t.Fatal("accepted proof as first command")
	}
	if _, err = readCommandPlan(store.StepRow{}, []string{"test"}, []string{value, value}); err == nil {
		t.Fatal("accepted duplicate metadata")
	}
}

func TestWriterCommandSeries(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	f := newCommandFixture(t, nil, "")
	dir := commandEnvRepo(t, commandEnvBareProject)
	home := t.TempDir()
	stepGateWriteFile(t, filepath.Join(home, "orrery", "pools.toml"), `[pools.gate]
host = "local"
cap = 1
members = ["slot"]
wake = ["/bin/sh","-c","exit 0"]
status = ["/bin/sh","-c","exit 0"]
admit = ["/bin/sh","-c","exit 0"]
wake_limit = 60
status_limit = 60
admit_limit = 60
`)
	f.runs.cfg.Environ = gateEnv("XDG_CONFIG_HOME=" + home)
	at := commandTestTime()
	epic := store.ChangeRow{
		ID:         "demo-repo-0a1b2c3/series",
		Host:       commandHostName,
		Repository: dir,
		Title:      "Series",
		Phase:      "accepted",
		Created:    at,
		Changed:    at,
	}
	if err := f.st.CreateEpic(ctx, epic); err != nil {
		t.Fatal(err)
	}
	writer := store.StepAdd{
		ID:        commandCaller,
		Agent:     "engineer",
		Agents:    `{"engineer":{"tools":["Bash"]}}`,
		Host:      commandHostName,
		Workspace: dir,
		Role:      "implementer",
		Epic:      epic.ID,
		Task:      "T1",
	}
	session := store.EngineAdd{ID: writer.ID, Kind: store.KindStep, Dir: dir, Host: writer.Host, State: "working"}
	if err := f.st.ApplyEngine(ctx, []store.EngineOp{writer, session}, at); err != nil {
		t.Fatal(err)
	}
	b := grants.NewBroker(
		grants.Config{Host: "controller", Hosts: map[string]grants.HostProcesses{writer.Host: nil}, Store: f.st,
			MemberAdmission: true, Sample: func(context.Context, string) (grants.HostState, error) {
				return grants.HostState{CPUs: 4, MemTotal: 4 << 30, MemAvailable: 3 << 30, PressureRead: true}, nil
			}},
	)
	t.Cleanup(b.Close)
	wakes := make(chan struct{}, 4)
	b.OnFleetWake(func(w grants.FleetWake) {
		if slices.Contains(w.Reasons, grants.FleetWakeMember) {
			wakes <- struct{}{}
		}
	})
	f.runs.cfg.Pools = b
	svc := &commandService{runs: f.runs}
	commands := [][]string{{"/bin/sh", "-c", "echo first"}, {"/bin/sh", "-c", "echo second"}}
	var grant string
	for i, args := range commands {
		run := &v1.RunCommandRequest{
			Dir:   dir,
			Argv:  args,
			Limit: 30,
			Estimate: &fleetv1.FleetDimensions{
				CpuCores:  proto.Float64(1),
				RamBytes:  proto.Int64(1 << 30),
				GpuCount:  proto.Int64(0),
				VramBytes: proto.Int64(0),
			},
		}
		req := connect.NewRequest(&v1.StartCommandRequest{Run: run})
		req.Header().Set(protocol.HeaderSession, writer.ID)
		if i == 0 {
			plan, err := protocol.EncodeRelated(commands[1:])
			if err != nil {
				t.Fatal(err)
			}
			req.Header().Set(protocol.HeaderCommandRelated, plan)
		}
		resp, err := svc.StartCommand(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			select {
			case <-wakes:
			case <-ctx.Done():
				t.Fatal("missing first offer", b.MemberOffers())
			}
			offers := b.MemberOffers()
			rows, n, idxErr := memberIndex(offers)
			if idxErr != nil || n != 1 || !strings.Contains(rows, "echo second") ||
				!strings.Contains(rows, `"limitSeconds":30`) {
				t.Fatalf("incomplete series %s %v", rows, idxErr)
			}
			ds, readErr := readMembers(offers, []byte(localSeriesAnswer))
			if readErr != nil {
				t.Fatal(readErr)
			}
			if decisionErr := b.DecideMembers(ctx, ds); decisionErr != nil {
				t.Fatal(decisionErr)
			}
		}
		id, err := commandRunRow(resp.Msg.GetId())
		if err != nil {
			t.Fatal(err)
		}
		for {
			select {
			case <-ctx.Done():
				t.Fatal("command did not finish")
			case <-wakes:
				t.Fatal("second Warden call", b.MemberOffers())
			case event := <-f.events:
				if event.ev.Ended == nil {
					continue
				}
				if event.id != id || event.ev.Ended.State != commandExited || event.ev.Ended.Exit != 0 {
					t.Fatalf("command %d: %+v", i, event.ev.Ended)
				}
			}
			break
		}
		got := f.stored(store.CommandRun{ID: id})
		if string(got.End.Stdout) != strings.TrimPrefix(args[2], "echo ")+"\n" {
			t.Fatalf("unexpected output %q", got.End.Stdout)
		}
		if got.Grant == "" || got.Grant == grant || got.Machine != writer.Host || got.Limit != 30*time.Second ||
			!slices.Equal(got.Argv, args) {
			t.Fatalf("wrong grant for command %d: %+v", i, got)
		}
		grant = got.Grant
	}
}
