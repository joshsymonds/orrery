package native_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/jsonschema-go/jsonschema"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/native"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	rpc "github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	"github.com/joshsymonds/vada/internal/protocol"
)

const (
	caller   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	stepID   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	revision = "cccccccccccccccccccccccccccccccccccccccc"
	finding  = `{"id":"one","axis":"performance","claim":"quadratic","anchor":"loop.go:9","reproduce":"double input"}`
	review   = `{"status":"done","summary":"reviewed","findings":[` + finding + `]}`
)

func engineering() native.Job {
	return native.Job{
		Kind:       "engineering",
		Prompt:     "Fix the loop.\n",
		Agent:      "eval-test",
		Model:      "example-model",
		Harness:    "codex",
		Effort:     "high",
		Workspace:  "/home/user/project",
		Revision:   revision,
		OwnedPaths: []string{"loop.go", "loop_test.go"},
	}
}

func discovery() native.Job {
	j := engineering()
	j.Kind, j.Axes, j.OwnedPaths, j.Prompt = "discovery", []string{"conformance", "controls"}, nil, "Review the loop.\n"
	return j
}

type engine struct {
	rpc.UnimplementedStepsHandler
	t                                                  *testing.T
	opened                                             atomic.Bool
	started                                            chan struct{}
	start                                              atomic.Pointer[v1.StartStepRequest]
	models, reads, stops, lists                        atomic.Int32
	badOpening, disconnect, changeEffort, refused      bool
	lostStart, invalidID, failList, failStop, cutShort bool
	listed                                             []*v1.Step
	agent                                              *v1.StepAgent
	codexModels                                        []string
	cancel                                             context.CancelFunc
	row                                                *v1.Step
}

func serve(t *testing.T, j native.Job) (native.Config, *engine) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "vada-eval")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := native.Config{Socket: filepath.Join(dir, "sessions.sock"), Caller: caller, Generation: 7, Host: "sandbox"}
	listener, err := net.Listen("unix", cfg.Socket)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(cfg.Socket, 0600); err != nil {
		t.Fatal(err)
	}
	e := &engine{t: t, started: make(chan struct{}), agent: &v1.StepAgent{
		Agent: j.Agent, Harness: j.Harness, Model: j.Model, Effort: j.Effort,
	}, row: &v1.Step{
		Id:        stepID,
		Caller:    caller,
		Host:      cfg.Host,
		Workspace: j.Workspace,
		Revision:  j.Revision,
		Agent:     j.Agent,
		Harness:   j.Harness,
		Model:     j.Model,
		ReadOnly:  j.Kind == "discovery",
		End:       "done",
		Status:    "done",
		Result:    `{"status":"done","summary":"committed and tested"}`,
	}}
	if e.row.ReadOnly {
		e.row.Result = review
		cfg.Generation = 0
	}
	generation := strconv.FormatInt(cfg.Generation, 10)
	mux := http.NewServeMux()
	mux.Handle(rpc.NewStepsHandler(e))
	mux.Handle(rpc.NewChangesHandler(e))
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(protocol.HeaderSession) != caller || r.Header.Get(protocol.HeaderGeneration) != generation ||
			r.Header.Get(protocol.HeaderTmux) != "" || r.Header.Get(protocol.HeaderHost) != "" {
			t.Errorf("%s wrong caller headers %v", r.URL.Path, r.Header)
		}
		mux.ServeHTTP(w, r)
	})}
	go func() {
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	t.Cleanup(func() { server.Close() })
	return cfg, e
}

func (e *engine) ListStepModels(
	context.Context,
	*connect.Request[v1.ListStepModelsRequest],
) (*connect.Response[v1.ListStepModelsResponse], error) {
	agent := proto.CloneOf(e.agent)
	if e.models.Add(1) > 1 && e.changeEffort {
		agent.Effort = "low"
	}
	return connect.NewResponse(&v1.ListStepModelsResponse{
		Agents: []*v1.StepAgent{agent}, CodexModels: e.codexModels,
	}), nil
}

func (e *engine) Watch(
	ctx context.Context,
	_ *connect.Request[v1.ChangesWatchRequest],
	s *connect.ServerStream[v1.ChangesWatchResponse],
) error {
	if e.models.Load() == 0 {
		e.t.Error("watch before preflight")
	}
	e.opened.Store(!e.badOpening)
	if err := s.Send(&v1.ChangesWatchResponse{Opened: !e.badOpening}); err != nil || e.badOpening {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-e.started:
	}
	if err := s.Send(&v1.ChangesWatchResponse{Sessions: []string{"unrelated"}}); err != nil || e.disconnect {
		return err
	}
	for range 2 {
		if err := s.Send(&v1.ChangesWatchResponse{Sessions: []string{caller, stepID}}); err != nil || e.cutShort {
			return err
		}
	}
	<-ctx.Done()
	return ctx.Err()
}

func (e *engine) StartStep(
	_ context.Context,
	r *connect.Request[v1.StartStepRequest],
) (*connect.Response[v1.StartStepResponse], error) {
	if !e.opened.Load() {
		e.t.Error("start before opened")
	}
	if e.start.CompareAndSwap(nil, r.Msg) {
		close(e.started)
	} else {
		e.t.Error("repeated start")
	}
	if e.refused {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("workspace refused"))
	}
	if e.lostStart {
		if e.cancel != nil {
			e.cancel()
		}
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("lost start response"))
	}
	if e.invalidID {
		return connect.NewResponse(&v1.StartStepResponse{Id: caller}), nil
	}
	return connect.NewResponse(&v1.StartStepResponse{Id: stepID}), nil
}

func (e *engine) ListSteps(
	_ context.Context,
	r *connect.Request[v1.ListStepsRequest],
) (*connect.Response[v1.ListStepsResponse], error) {
	if r.Msg.Running || e.start.Load() == nil {
		e.t.Error("expected caller listing after start")
	}
	e.lists.Add(1)
	if e.failList {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("list failed"))
	}
	return connect.NewResponse(&v1.ListStepsResponse{Steps: e.listed}), nil
}

func (e *engine) StepStatus(
	_ context.Context,
	r *connect.Request[v1.StepStatusRequest],
) (*connect.Response[v1.StepStatusResponse], error) {
	if r.Msg.Id != stepID {
		e.t.Errorf("status for %q", r.Msg.Id)
	}
	row := proto.CloneOf(e.row)
	if e.reads.Add(1) == 1 {
		row.End, row.Status, row.Result = "", "", ""
	}
	if e.cancel != nil {
		e.cancel()
	}
	return connect.NewResponse(&v1.StepStatusResponse{Step: row}), nil
}

func (e *engine) StopStep(
	_ context.Context,
	r *connect.Request[v1.StopStepRequest],
) (*connect.Response[v1.StopStepResponse], error) {
	if r.Msg.Id != stepID {
		e.t.Errorf("stop for %q", r.Msg.Id)
	}
	e.stops.Add(1)
	if e.failStop {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("stop failed"))
	}
	return connect.NewResponse(&v1.StopStepResponse{}), nil
}

func TestRun(t *testing.T) {
	for _, j := range []native.Job{engineering(), discovery()} {
		t.Run(j.Kind, func(t *testing.T) {
			cfg, e := serve(t, j)
			t.Setenv("VADA_SESSION", "ambient")
			t.Setenv("VADA_SESSION_GENERATION", "42")
			t.Setenv("VADA_SOCKET", "/no/such/socket")
			got, err := native.Run(t.Context(), cfg, j)
			if err != nil || got.StepID != stepID || got.Status != "complete" || got.ListUSD != nil ||
				got.RoutedUSD != nil ||
				got.Response.Patch != "" {
				t.Fatalf("result %+v, error %v", got, err)
			}
			if e.reads.Load() != 2 || e.stops.Load() != 0 {
				t.Fatalf("reads %d stops %d", e.reads.Load(), e.stops.Load())
			}
			r := e.start.Load()
			if r == nil || r.Host != cfg.Host || r.Agent != j.Agent || r.Workspace != j.Workspace ||
				r.Revision != j.Revision || r.ReadOnly != (j.Kind == "discovery") ||
				!slices.Equal(r.OwnedPaths, j.OwnedPaths) {
				t.Fatalf("wrong target or scope %v", r)
			}
			if r.Model != "" || r.Harness != "" || r.Effort != "" {
				t.Fatalf("mixed named agent and ad hoc selection %v", r)
			}
			if r.Purpose == "" || !strings.HasSuffix(r.Prompt, j.Prompt) {
				t.Fatalf("bad assignment %v", r)
			}
			checkSchema(t, r.Schema, e.row.Result)
			if r.ReadOnly {
				want := bench.Finding{
					ID:        "one",
					Axis:      "performance",
					Claim:     "quadratic",
					Anchor:    "loop.go:9",
					Reproduce: "double input",
					Basis:     "candidate",
				}
				if got.Response.Summary != "reviewed" || !slices.Equal(got.Response.Findings, []bench.Finding{want}) ||
					!strings.Contains(r.Prompt, "conformance, controls") || !strings.Contains(r.Schema, `"findings"`) {
					t.Fatalf("review %+v, start %v", got, r)
				}
				return
			}
			if got.Response.Summary != "committed and tested" || strings.Contains(r.Schema, "patch") ||
				strings.Contains(r.Prompt, "unified diff") ||
				!strings.Contains(r.Schema, `"summary"`) ||
				!strings.Contains(r.Prompt, "commit") ||
				!strings.Contains(r.Prompt, "test") ||
				!strings.Contains(r.Prompt, "loop_test.go") {
				t.Fatalf("engineering %+v, start %v", got, r)
			}
		})
	}
}

func checkSchema(t *testing.T, raw, reply string) {
	t.Helper()
	var schema jsonschema.Schema
	if err := json.Unmarshal([]byte(raw), &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	var answer map[string]any
	if err = json.Unmarshal([]byte(reply), &answer); err != nil {
		t.Fatal(err)
	}
	if err = resolved.Validate(answer); err != nil {
		t.Fatalf("schema rejected valid return: %v", err)
	}
	answer["patch"] = "proposal"
	if resolved.Validate(answer) == nil {
		t.Error("schema allows proposed patch")
	}
}

func TestStop(t *testing.T) {
	for _, mode := range []string{"cancel", "disconnect", "model", "caller", "revision", "readOnly", "workspace", "host", "agent", "harness", "id"} {
		t.Run(mode, func(t *testing.T) {
			j := engineering()
			cfg, e := serve(t, j)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch mode {
			case "cancel":
				e.cancel = cancel
			case "disconnect":
				e.disconnect = true
			case "model":
				e.row.Model = "fallback"
			case "caller":
				e.row.Caller = "someone"
			case "revision":
				e.row.Revision = "another"
			case "readOnly":
				e.row.ReadOnly = true
			case "workspace":
				e.row.Workspace = "/other"
			case "host":
				e.row.Host = "another"
			case "agent":
				e.row.Agent = "eval-another"
			case "harness":
				e.row.Harness = "another"
			case "id":
				e.row.Id = caller
			}
			got, err := native.Run(ctx, cfg, j)
			if err == nil || got.Status != "infrastructure" || got.StepID != stepID || e.stops.Load() != 1 {
				t.Fatalf("result %+v, error %v, stops %d", got, err, e.stops.Load())
			}
			if mode == "disconnect" && e.reads.Load() != 0 {
				t.Error("read unrelated event")
			}
		})
	}
}

func TestDeadline(t *testing.T) {
	j := engineering()
	cfg, e := serve(t, j)
	ctx, cancel := context.WithDeadline(t.Context(), time.Time{})
	defer cancel()
	got, err := native.Run(ctx, cfg, j)
	if got.Status != "timeout" || !errors.Is(err, context.DeadlineExceeded) || e.start.Load() != nil {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestAdmission(t *testing.T) {
	j := engineering()
	cfg, e := serve(t, j)
	t.Setenv("VADA_SESSION", caller)
	t.Setenv("VADA_SOCKET", filepath.Join(filepath.Dir(cfg.Socket), "vadad.sock"))
	for _, change := range []func(*native.Config, *native.Job){
		func(c *native.Config, _ *native.Job) { c.Socket = "" },
		func(c *native.Config, _ *native.Job) { c.Socket = "vada-eval/sessions.sock" },
		func(c *native.Config, _ *native.Job) { c.Caller = "" },
		func(c *native.Config, _ *native.Job) { c.Caller = "d311beefaaaaaaaaaaaaaaaaaaaaaaaa" },
		func(c *native.Config, _ *native.Job) { c.Generation = -1 },
		func(c *native.Config, _ *native.Job) { c.Host = "" },
		func(_ *native.Config, j *native.Job) { j.Agent = "writer" },
		func(_ *native.Config, j *native.Job) { j.Model = "" },
		func(_ *native.Config, j *native.Job) { j.Harness = "" },
		func(_ *native.Config, j *native.Job) { j.Effort = "" },
		func(_ *native.Config, j *native.Job) { j.Kind = "unknown" },
		func(_ *native.Config, j *native.Job) { j.Workspace = "." },
		func(_ *native.Config, j *native.Job) { j.Revision = "HEAD" },
		func(_ *native.Config, j *native.Job) { j.Prompt = "  " },
		func(_ *native.Config, j *native.Job) { j.OwnedPaths = nil },
		func(_ *native.Config, j *native.Job) { j.OwnedPaths = []string{"../other"} },
		func(_ *native.Config, j *native.Job) { j.Axes = []string{"controls"} },
		func(_ *native.Config, j *native.Job) { *j = discovery(); j.Axes = nil },
		func(_ *native.Config, j *native.Job) { *j = discovery(); j.Axes = slices.Clone(bench.Axes) },
		func(_ *native.Config, j *native.Job) { *j = discovery(); j.OwnedPaths = []string{"."} },
		func(_ *native.Config, j *native.Job) { *j = discovery(); j.Axes = []string{"other"} },
		func(_ *native.Config, j *native.Job) { *j = discovery(); j.Axes = []string{"controls", "controls"} },
	} {
		c, job := cfg, j
		change(&c, &job)
		if got, err := native.Run(t.Context(), c, job); err == nil || got.Status != "infrastructure" {
			t.Errorf("accepted %+v %+v", c, job)
		}
	}
	if e.models.Load() != 0 {
		t.Error("contacted controller on invalid input")
	}
}

func TestPrivateSocket(t *testing.T) {
	cfg, e := serve(t, engineering())
	refuse := func() {
		t.Helper()
		if got, err := native.Run(
			t.Context(),
			cfg,
			engineering(),
		); err == nil || got.Status != "infrastructure" ||
			e.models.Load() != 0 {
			t.Fatalf("result %+v, error %v, calls %d", got, err, e.models.Load())
		}
	}
	dir := filepath.Dir(cfg.Socket)
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	refuse()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfg.Socket, 0660); err != nil {
		t.Fatal(err)
	}
	refuse()
	if err := os.Chmod(cfg.Socket, 0600); err != nil {
		t.Fatal(err)
	}
	prod := filepath.Join(filepath.Dir(dir), "vada")
	if err := os.Rename(dir, prod); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(prod, dir); err != nil {
		t.Fatal(err)
	}
	refuse()
	cfg.Socket = filepath.Join(prod, "sessions.sock")
	refuse()
}

func TestSelection(t *testing.T) {
	for _, mode := range []string{"missing", "harness", "model", "effort", "drift", "opening"} {
		t.Run(mode, func(t *testing.T) {
			j := engineering()
			cfg, e := serve(t, j)
			switch mode {
			case "missing":
				j.Agent = "eval-other"
			case "harness":
				j.Harness = "other"
			case "model":
				j.Model = "other"
			case "effort":
				j.Effort = "low"
			case "drift":
				e.changeEffort = true
			case "opening":
				e.badOpening = true
			}
			got, err := native.Run(t.Context(), cfg, j)
			if err == nil || got.Status != "infrastructure" || (e.start.Load() != nil) != (mode == "drift") {
				t.Fatalf("result %+v, error %v, start %v", got, err, e.start.Load())
			}
		})
	}
}

func TestAnswers(t *testing.T) {
	const blocked = `{"status":"blocked","summary":"missing source"}`
	for _, tc := range []struct {
		name                    string
		job                     native.Job
		end, status, body, want string
	}{
		{"empty harness failure", engineering(), "returned", "harness_failure", `{"status":"harness_failure","summary":" "}`, "infrastructure"},
		{"blocked", engineering(), "returned", "blocked", blocked, "blocked"},
		{"clean", discovery(), "done", "done", `{"status":"done","summary":"","findings":[]}`, "complete"},
		{"checks", engineering(), "checks_failed", "done", `{"status":"done","summary":"claims success"}`, "infrastructure"},
		{"conflict", engineering(), "done", "done", blocked, "infrastructure"},
		{"proposal", engineering(), "done", "done", `{"status":"done","summary":"","patch":"text"}`, "infrastructure"},
		{"missing", engineering(), "done", "done", `{"status":"done"}`, "infrastructure"},
		{"null", discovery(), "done", "done", `{"status":"done","summary":"","findings":null}`, "infrastructure"},
		{"invalid", discovery(), "done", "done", review + "{}", "infrastructure"},
		{"axis", discovery(), "done", "done", strings.Replace(review, "performance", "invented", 1), "infrastructure"},
		{"basis", discovery(), "done", "done", strings.Replace(review, `"claim"`, `"basis":"verified","claim"`, 1), "infrastructure"},
		{"anchor", discovery(), "done", "done", strings.Replace(review, "loop.go:9", "", 1), "infrastructure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, e := serve(t, tc.job)
			e.row.End, e.row.Status, e.row.Result = tc.end, tc.status, tc.body
			got, err := native.Run(t.Context(), cfg, tc.job)
			if got.Status != tc.want || (err != nil) != (tc.want == "infrastructure") || got.StepID != stepID ||
				e.stops.Load() != 0 {
				t.Fatalf("result %+v, error %v, stops %d", got, err, e.stops.Load())
			}
			if tc.want == "blocked" && got.Response.Summary != "missing source" {
				t.Error("lost blocker")
			}
		})
	}
}

func TestResolvedModel(t *testing.T) {
	const base = "gemini-4-neon"
	for _, tc := range []struct {
		name, harness, model, observed string
		ok                             bool
	}{
		{"effort", "antigravity", base, base + "-high", true},
		{"exact", "antigravity", base + "-high", base + "-high", true},
		{"double", "antigravity", base + "-high", base + "-high-high", false},
		{"wrongEffort", "antigravity", base, base + "-low", false},
		{"other", "antigravity", base, base + "-other-high", false},
		{"extra", "antigravity", base, base + "-high-other", false},
		{"claude", "claude", "example-pinned", "example-pinned", true},
		{"claudeSuffix", "claude", "example-pinned", "example-pinned-high", false},
		{"codexSuffix", "codex", "example-model", "example-model-high", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := engineering()
			j.Harness, j.Model = tc.harness, tc.model
			cfg, e := serve(t, j)
			e.row.Model = tc.observed
			got, err := native.Run(t.Context(), cfg, j)
			if (err == nil) != tc.ok || (got.Status == "complete") != tc.ok || got.Uncertain ||
				got.ResolvedModel != tc.observed {
				t.Fatalf("result %+v, error %v", got, err)
			}
		})
	}
	t.Run("registration", func(t *testing.T) {
		j := engineering()
		j.Harness, j.Model = "antigravity", base
		cfg, e := serve(t, j)
		e.agent.Model = base + "-high"
		if _, err := native.Run(t.Context(), cfg, j); err == nil || e.start.Load() != nil {
			t.Fatalf("registration mismatch allowed, error %v", err)
		}
	})
}

func TestRefusedStart(t *testing.T) {
	j := engineering()
	cfg, e := serve(t, j)
	e.refused = true
	got, err := native.Run(t.Context(), cfg, j)
	if err == nil || got.Uncertain || got.StepID != "" || e.lists.Load() != 0 || e.stops.Load() != 0 {
		t.Fatalf("result %+v, error %v, lists %d stops %d", got, err, e.lists.Load(), e.stops.Load())
	}
}

func TestLostStart(t *testing.T) {
	for _, mode := range []string{"running", "canceled", "invalidID", "ended", "stopFailed"} {
		t.Run(mode, func(t *testing.T) {
			j := discovery()
			j.Harness, j.Model = "antigravity", "gemini-4-neon"
			cfg, e := serve(t, j)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e.invalidID = mode == "invalidID"
			e.lostStart = !e.invalidID
			e.failStop = mode == "stopFailed"
			if mode == "canceled" {
				e.cancel = cancel
			}
			e.row.Model += "-high"
			e.row.Status, e.row.Result = "", ""
			wantStops := int32(1)
			if mode == "ended" {
				wantStops = 0
				e.row.End, e.row.Reason = "failed", "example failure"
			} else {
				e.row.End = ""
			}
			other := proto.CloneOf(e.row)
			other.Id, other.Workspace = strings.Repeat("c", 32), "/other"
			e.listed = []*v1.Step{other, e.row}
			got, err := native.Run(ctx, cfg, j)
			if err == nil || got.StepID != stepID || got.Status != "infrastructure" ||
				got.Uncertain != e.failStop || got.End != e.row.End || got.Reason != e.row.Reason ||
				got.ResolvedModel != e.row.Model ||
				e.lists.Load() != 1 || e.stops.Load() != wantStops || e.reads.Load() != 0 {
				t.Fatalf(
					"result %+v, error %v, lists %d stops %d reads %d",
					got,
					err,
					e.lists.Load(),
					e.stops.Load(),
					e.reads.Load(),
				)
			}
		})
	}
}

func TestUnresolvedStart(t *testing.T) {
	for _, mode := range []string{
		"missing", "ambiguous", "listFailed", "id", "caller", "workspace", "revision", "host",
		"agent", "readOnly", "harness", "model",
	} {
		t.Run(mode, func(t *testing.T) {
			j := engineering()
			cfg, e := serve(t, j)
			e.lostStart = true
			e.row.End, e.row.Status, e.row.Result = "", "", ""
			e.listed = []*v1.Step{e.row}
			switch mode {
			case "missing":
				e.listed = nil
			case "ambiguous":
				other := proto.CloneOf(e.row)
				other.Id = strings.Repeat("c", 32)
				e.listed = append(e.listed, other)
			case "listFailed":
				e.failList = true
			case "id":
				e.row.Id = caller
			case "caller":
				e.row.Caller = strings.Repeat("c", 32)
			case "workspace":
				e.row.Workspace = "/other"
			case "revision":
				e.row.Revision = strings.Repeat("d", 40)
			case "host":
				e.row.Host = "other"
			case "agent":
				e.row.Agent = "eval-other"
			case "readOnly":
				e.row.ReadOnly = true
			case "harness":
				e.row.Harness = "other"
			case "model":
				e.row.Model = "other"
			}
			got, err := native.Run(t.Context(), cfg, j)
			if err == nil || !strings.Contains(err.Error(), "lost start response") || !got.Uncertain ||
				got.StepID != "" || e.lists.Load() != 1 || e.stops.Load() != 0 || e.reads.Load() != 0 {
				t.Fatalf(
					"result %+v, error %v, lists %d stops %d reads %d",
					got,
					err,
					e.lists.Load(),
					e.stops.Load(),
					e.reads.Load(),
				)
			}
		})
	}
}

func TestStopFailure(t *testing.T) {
	j := engineering()
	cfg, e := serve(t, j)
	e.disconnect, e.failStop = true, true
	got, err := native.Run(t.Context(), cfg, j)
	if err == nil || !strings.Contains(err.Error(), "stop failed") || !got.Uncertain ||
		got.StepID != stepID || e.lists.Load() != 0 || e.stops.Load() != 1 {
		t.Fatalf("result %+v, error %v, lists %d stops %d", got, err, e.lists.Load(), e.stops.Load())
	}
}

func TestStepHistory(t *testing.T) {
	for _, mode := range []string{"first", "repair", "failed", "blocked", "malformed", "drift", "interrupted"} {
		t.Run(mode, func(t *testing.T) {
			j := engineering()
			cfg, e := serve(t, j)
			e.row.Checks = []*v1.StepCheck{
				{Round: 1, Name: "schema", Ok: true},
				{Round: 1, Name: "commit", Ok: true},
			}
			rounds := 1
			switch mode {
			case "repair", "failed":
				rounds = 2
				e.row.Checks[1].Ok = false
				e.row.Checks[1].Detail = "missing commit"
				e.row.Checks = append(e.row.Checks,
					&v1.StepCheck{Round: 2, Name: "schema", Ok: true},
					&v1.StepCheck{Round: 2, Name: "commit", Ok: mode == "repair"})
				if mode == "failed" {
					e.row.End, e.row.Reason = "checks_failed", "round 2 repeated round 1"
					e.row.Checks[3].Detail = "missing commit"
				}
			case "blocked":
				e.row.End, e.row.Status = "returned", "blocked"
				e.row.Result = `{"status":"blocked","summary":"missing input"}`
			case "malformed":
				e.row.Result = "{"
			case "drift":
				e.changeEffort = true
			case "interrupted":
				e.cutShort = true
				e.row.End, e.row.Status, e.row.Result = "", "", ""
				e.row.Checks[1].Ok = false
				e.row.Checks[1].Detail = "missing commit"
			}
			got, err := native.Run(t.Context(), cfg, j)
			wantErr := mode == "failed" || mode == "malformed" || mode == "drift" || mode == "interrupted"
			if (err != nil) != wantErr || got.Uncertain || got.End != e.row.End || got.Reason != e.row.Reason ||
				got.Rounds != rounds || got.ResolvedModel != e.row.Model {
				t.Fatalf("result %+v, error %v", got, err)
			}
			var checks []*v1.StepCheck
			history := got.Checks
			if err := json.Unmarshal(history, &checks); err != nil || len(checks) != len(e.row.Checks) {
				t.Fatalf("history %s, error %v", history, err)
			}
			for i, check := range checks {
				if !proto.Equal(check, e.row.Checks[i]) {
					t.Errorf("check %d = %v, want %v", i, check, e.row.Checks[i])
				}
			}
		})
	}
}

func TestReportedHarnessFailure(t *testing.T) {
	for _, job := range []native.Job{discovery(), engineering()} {
		t.Run(job.Kind, func(t *testing.T) {
			cfg, e := serve(t, job)
			body := `{"status":"harness_failure","summary":"Could not run tests because the shell failed to open a terminal"`
			if job.Kind == "discovery" {
				body += `,"findings":[]`
			}
			e.row.End, e.row.Status, e.row.Result = "returned", "harness_failure", body+"}"
			got, err := native.Run(t.Context(), cfg, job)
			if err != nil || got.Status != "harness_failure" || got.StepID != stepID ||
				!strings.Contains(got.Response.Summary, "terminal") {
				t.Fatalf("lost harness failure: %+v, %v", got, err)
			}
			req := e.start.Load()
			checkSchema(t, req.Schema, e.row.Result)
			if !strings.Contains(req.Prompt, "harness_failure") {
				t.Fatal("missing reporting instructions")
			}
		})
	}
}
