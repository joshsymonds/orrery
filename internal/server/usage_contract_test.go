package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

const replayPath = "testdata/usage/replay.json"

type usageScenario struct {
	Key           string
	StoredActions map[string][]string
	Steps         []usageStep
}

type usageStep struct {
	Name     string
	Now      int64
	Event    string
	Response json.RawMessage
	Binary   []byte
	Expected struct {
		Mode string
		Rows map[string]expectedAccount
	}
	decoded *v1.UsageReadingsResponse
}

// These are display expectations, not a second representation of the RPC.
type expectedAccount struct {
	Label       string
	Sources     []string
	Actions     []string
	Current     *bool
	IsDefault   *bool
	Unavailable bool
	Windows     map[string]expectedWindow
}

type expectedWindow struct {
	Label     string
	Period    *string
	Percent   *int
	Age       *int64
	Reset     any // seconds remaining, "Reset unknown" or "Expired"
	Freshness string
	Status    *string
	Limited   *bool
}

func loadUsageReplay(t *testing.T) []usageScenario {
	t.Helper()
	data, err := os.ReadFile("../../" + replayPath)
	if err != nil {
		t.Fatal(err)
	}
	var replay struct{ Scenarios []usageScenario }
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&replay); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range replay.Scenarios {
		for i := range scenario.Steps {
			s := &scenario.Steps[i]
			if s.Event == "response" {
				s.decoded = new(v1.UsageReadingsResponse)
				if err := protojson.Unmarshal(s.Response, s.decoded); err != nil {
					t.Fatalf("%s/%s: %v", scenario.Key, s.Name, err)
				}
			} else if s.Response != nil || s.Binary != nil {
				t.Fatalf("%s/%s: unexpected payload for %s", scenario.Key, s.Name, s.Event)
			}
		}
	}
	return replay.Scenarios
}

// Serve the generated handler in memory, including Connect's content negotiation and error serialization.
type replayService struct {
	orreryv1connect.UnimplementedUsageHandler
	response *v1.UsageReadingsResponse
}

func (s replayService) Readings(
	context.Context,
	*connect.Request[v1.UsageReadingsRequest],
) (*connect.Response[v1.UsageReadingsResponse], error) {
	if s.response == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("synthetic read failure"))
	}
	return connect.NewResponse(s.response), nil
}

type replayTransport struct{ http.Handler }

func (r replayTransport) Do(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func roundTripUsage(t *testing.T, s usageStep) {
	t.Helper()
	if s.Event == "advance" || s.Event == "resume" {
		return // no RPC at a clock-only step
	}
	if s.decoded != nil {
		var binary v1.UsageReadingsResponse
		if err := proto.Unmarshal(s.Binary, &binary); err != nil || !proto.Equal(&binary, s.decoded) {
			t.Fatalf("%s: lite bytes %v (%v), JSON %v", s.Name, &binary, err, s.decoded)
		}
	}
	_, handler := orreryv1connect.NewUsageHandler(replayService{response: s.decoded})
	for _, opts := range [][]connect.ClientOption{nil, {connect.WithProtoJSON()}} {
		client := orreryv1connect.NewUsageClient(replayTransport{handler}, "http://fixture.invalid", opts...)
		resp, err := client.Readings(t.Context(), connect.NewRequest(&v1.UsageReadingsRequest{}))
		if s.Event == "failure" {
			if connect.CodeOf(err) != connect.CodeUnavailable {
				t.Fatalf("%s: want unavailable, got %v", s.Name, err)
			}
		} else if err != nil || !proto.Equal(resp.Msg, s.decoded) {
			t.Fatalf("%s: Readings %v (%v), want %v", s.Name, resp, err, s.decoded)
		}
	}
}

// Frozen before field 2. No descriptor or field number here comes from the current bindings.
func oldUsageResponse(t *testing.T) *dynamicpb.Message {
	t.Helper()
	var schema descriptorpb.FileDescriptorProto
	err := prototext.Unmarshal([]byte(`name:"before.proto" syntax:"proto3"
	message_type:{name:"Response"
	  field:{name:"readings" number:1 type:TYPE_MESSAGE type_name:".Reading" label:LABEL_REPEATED}}
	message_type:{name:"Reading"
	  oneof_decl:{name:"_utilization"} oneof_decl:{name:"_reset"}
	  field:{name:"account" number:1 type:TYPE_STRING}
	  field:{name:"claim" number:2 type:TYPE_STRING}
	  field:{name:"utilization" number:3 type:TYPE_DOUBLE proto3_optional:true oneof_index:0}
	  field:{name:"reset" number:4 type:TYPE_INT64 proto3_optional:true oneof_index:1}
	  field:{name:"status" number:5 type:TYPE_STRING}
	  field:{name:"observed" number:6 type:TYPE_INT64}
	  field:{name:"dropped" number:7 type:TYPE_BOOL}}`), &schema)
	if err != nil {
		t.Fatal(err)
	}
	file, err := protodesc.NewFile(&schema, nil)
	if err != nil {
		t.Fatal(err)
	}
	return dynamicpb.NewMessage(file.Messages().ByName("Response"))
}

func TestUsageContract(t *testing.T) {
	scenarios := loadUsageReplay(t)
	steps := make(map[string]usageStep)
	for _, scenario := range scenarios {
		for _, s := range scenario.Steps {
			steps[scenario.Key+"/"+s.Name] = s
		}
	}
	legacy := steps["legacy/old-server"]
	both := steps["mixed/accounts"]
	t.Run("BinaryAndJSONRoundTrip", func(t *testing.T) {
		for _, scenario := range scenarios {
			trace := make([]string, 0, len(scenario.Steps))
			for _, s := range scenario.Steps {
				roundTripUsage(t, s)
				trace = append(trace, s.Name)
			}
			t.Logf("%s: Connect binary + JSON, lite parity, events: %s", scenario.Key, strings.Join(trace, ", "))
		}
	})
	t.Run("OldClient", func(t *testing.T) {
		want := oldUsageResponse(t)
		got := dynamicpb.NewMessage(want.Descriptor())
		if err := protojson.Unmarshal(legacy.Response, want); err != nil {
			t.Fatal(err)
		}
		if err := proto.Unmarshal(both.Binary, got); err != nil || len(got.GetUnknown()) == 0 {
			t.Fatalf("missing unknown snapshot: %v (%v)", got, err)
		}
		got.SetUnknown(nil)
		if !proto.Equal(got, want) {
			t.Fatalf("old binary: %v, want %v", got, want)
		}
		jsonCodec := protojson.UnmarshalOptions{DiscardUnknown: true}
		if err := jsonCodec.Unmarshal(both.Response, got); err != nil || !proto.Equal(got, want) {
			t.Fatalf("old JSON: %v (%v), want %v", got, err, want)
		}
		t.Logf("ignored snapshot, preserved %v", got)
	})
	t.Run("LegacyServer", func(t *testing.T) {
		old := oldUsageResponse(t)
		if err := proto.Unmarshal(legacy.Binary, old); err != nil {
			t.Fatal(err)
		}
		wire, err := proto.Marshal(old)
		if err != nil {
			t.Fatal(err)
		}
		var got v1.UsageReadingsResponse
		if err := proto.Unmarshal(wire, &got); err != nil {
			t.Fatal(err)
		}
		want := &v1.UsageReadingsResponse{Readings: []*v1.UsageReading{
			{
				Account:     "old",
				Claim:       "5h",
				Utilization: new(0.0),
				Reset_:      new(int64(1800000100)),
				Status:      "allowed",
				Observed:    1799999990,
				Dropped:     true,
			},
			{Account: "old", Claim: "overage", Status: "rejected", Observed: 1799999995},
		}}
		if !proto.Equal(&got, want) || !proto.Equal(legacy.decoded, want) {
			t.Fatalf("legacy: %v, want %v without snapshot", &got, want)
		}
		t.Logf("absent snapshot, not empty: %v", &got)
	})
	snapshot := func(key string) *v1.UsageAccountSnapshot { return steps[key].decoded.GetAccountSnapshot() }
	t.Run("ZeroVsAbsent", func(t *testing.T) {
		windows := snapshot("presence/limits").Rows[0].Windows
		zero, status, never := windows[0], windows[1], windows[2]
		if zero.Utilization == nil || zero.GetUtilization() != 0 || zero.Limited == nil || zero.GetLimited() ||
			status.Utilization != nil || status.GetStatus() != "rejected" || !status.GetLimited() || status.ResetAt != nil ||
			never.ObservedAt != nil || never.Limited != nil || never.Utilization != nil {
			t.Fatalf("presence lost: %v", windows)
		}
		t.Logf("zero, limited status only, never observed: %v", windows)
	})
	t.Run("MixedProviders", func(t *testing.T) {
		rows := both.decoded.GetAccountSnapshot().Rows
		maxRow, work, other := rows[0], rows[1], rows[2]
		if maxRow.Identity.Provider != "claude" || work.Identity.Provider != "codex" ||
			other.Identity.Provider != "codex" || maxRow.Identity.GetAccountKey() != work.Identity.GetAccountKey() ||
			work.Identity.GetAccountKey() == other.Identity.GetAccountKey() || work.Label != other.Label ||
			len(work.Sources) != 2 || !proto.Equal(work.Sources[0], other.Sources[0]) {
			t.Fatalf("provider, account or source conflated: %v", rows)
		}
		unknown := rows[3]
		if unknown.Identity.GetSourceKey() == "" || unknown.Sources[0].GetHost() != work.Sources[0].GetHost() ||
			unknown.Current != nil || unknown.IsDefault != nil || unknown.StoredAccountId != nil {
			t.Fatalf("shared host must not imply account linkage: %v", unknown)
		}
		if work.Windows[0].GetDurationSeconds() != 604800 || other.Windows[0].GetDurationSeconds() != 18000 ||
			work.Windows[0].GetResetAt() == work.Windows[1].GetResetAt() {
			t.Fatalf("Codex windows conflated: %v, %v", work.Windows, other.Windows)
		}
		switched := snapshot("mixed/default-switch").Rows
		if !maxRow.GetIsDefault() || work.GetIsDefault() || !switched[1].GetIsDefault() || switched[0].GetIsDefault() {
			t.Fatalf("wrong defaults after switch: %v", switched)
		}
		t.Logf(
			"%v and %v share label %s, sources %v; default switched from %s to %s",
			work.Identity,
			other.Identity,
			work.Label,
			work.Sources,
			maxRow.GetStoredAccountId(),
			work.GetStoredAccountId(),
		)
	})
	t.Run("SourceOnlyQuota", func(t *testing.T) {
		s := steps["native/before-traffic"].decoded
		rows := s.AccountSnapshot.Rows
		if len(s.Readings) != 0 || len(rows) != 2 ||
			rows[0].Identity.GetSourceKey() == rows[1].Identity.GetSourceKey() ||
			rows[0].Windows[0].GetUtilization() != 0.18 ||
			rows[0].Windows[0].DurationSeconds != nil ||
			rows[0].Windows[0].ResetAt != nil {
			t.Fatalf("quota before traffic: %v", s)
		}
		for _, r := range rows {
			if r.Identity.GetAccountKey() != "" || r.Identity.GetSourceKey() != r.Sources[0].Key ||
				r.StoredAccountId != nil ||
				r.Current != nil ||
				r.IsDefault != nil {
				t.Fatalf("unresolved source gained authority: %v", r)
			}
		}
		t.Logf("no gateway accounts, distinct native sources: %v", rows)
	})
	t.Run("CompleteEmptyVsIncomplete", func(t *testing.T) {
		gap, empty := snapshot("withdrawal/incomplete-empty"), snapshot("withdrawal/complete-empty")
		if gap == nil || gap.Complete || !empty.GetComplete() ||
			len(gap.Rows)+len(empty.Rows)+len(gap.Removals)+len(empty.Removals) != 0 ||
			gap.Revision >= empty.Revision {
			t.Fatalf("gap %v, empty %v", gap, empty)
		}
		t.Logf("retain on %v; clear on %v", gap, empty)
	})
	t.Run("ExplicitRemoval", func(t *testing.T) {
		period := snapshot("withdrawal/withdraw-period").Removals[0]
		source := snapshot("withdrawal/remove-source").Removals[0]
		if period.GetPeriodKey() != "p" || period.GetClaim() != "primary" || period.Identity.GetAccountKey() != "k1" ||
			source.Claim != nil || source.Identity.GetSourceKey() != "n1" || snapshot("withdrawal/late-seed").Revision >= snapshot("withdrawal/remove-source").Revision {
			t.Fatalf("scoped withdrawal: %v %v", period, source)
		}
		t.Logf("withdraw %v then %v; late seed must not resurrect either", period, source)
	})
	t.Run("SharedExpectedRows", func(t *testing.T) {
		for _, scenario := range scenarios {
			t.Run(scenario.Key, func(t *testing.T) { checkUsageScenario(t, scenario) })
		}
		checkUsageTransitions(t, steps)
	})
	t.Run("UsageDocs", func(t *testing.T) { checkUsageDocs(t, scenarios, steps) })
}

func quotaKey(id *v1.UsageAccountSnapshot_Identity) string {
	if id.GetAccountKey() != "" {
		return id.Provider + "/account/" + id.GetAccountKey()
	}
	return id.GetProvider() + "/source/" + id.GetSourceKey()
}

type replayAccount struct {
	row     *v1.UsageAccountSnapshot_Row
	windows map[string]*v1.UsageAccountSnapshot_Window
}

// Fold only wire inputs; retain references to original observations, never to earlier expected rows.
func applyQuota(rows map[string]replayAccount, snapshot *v1.UsageAccountSnapshot) {
	if snapshot.Complete {
		clear(rows)
	}
	for _, row := range snapshot.Rows {
		key := quotaKey(row.Identity)
		windows := rows[key].windows
		if windows == nil {
			windows = make(map[string]*v1.UsageAccountSnapshot_Window)
		}
		for _, w := range row.Windows {
			windows[w.Claim] = w
		}
		rows[key] = replayAccount{row, windows}
	}
	for _, drop := range snapshot.Removals {
		key := quotaKey(drop.Identity)
		windows := rows[key].windows
		if drop.Claim == nil {
			delete(rows, key)
		} else if w := windows[*drop.Claim]; w != nil && (drop.PeriodKey == nil || drop.GetPeriodKey() == w.GetPeriodKey()) {
			delete(windows, *drop.Claim)
		}
	}
}

func displayWindow(w *v1.UsageAccountSnapshot_Window, now int64) expectedWindow {
	label := w.Claim
	switch w.Claim {
	case "primary", "secondary":
		label = strings.ToUpper(label[:1]) + label[1:]
		switch w.GetDurationSeconds() {
		case 18000:
			label += " 5h"
		case 604800:
			label += " 7d"
		}
	case "7d_oi":
		label = "Fable 7d_oi"
	}
	out := expectedWindow{Label: label, Period: w.PeriodKey, Reset: "Reset unknown", Freshness: "No reading yet"}
	if w.ObservedAt == nil {
		return out
	}
	out.Age = new(now - *w.ObservedAt)
	if w.UtilizationObservedAt != nil {
		out.Age = new(now - *w.UtilizationObservedAt)
	}
	if w.ResetAt != nil {
		if now >= *w.ResetAt {
			out.Reset, out.Freshness = "Expired", "Expired"
			return out
		}
		out.Reset = float64(*w.ResetAt - now)
	}
	out.Status, out.Limited, out.Freshness = w.Status, w.Limited, "Unknown"
	if w.StaleAt != nil {
		out.Freshness = "Fresh"
		if now >= *w.StaleAt {
			out.Freshness = "Stale"
		}
	}
	if w.Utilization != nil {
		out.Percent = new(int(math.Round(100 * *w.Utilization)))
	}
	return out
}

func checkUsageScenario(t *testing.T, scenario usageScenario) {
	t.Helper()
	var revision uint64
	var now int64
	var mode string
	rows := make(map[string]replayAccount)
	for _, step := range scenario.Steps {
		if step.Now < now {
			t.Fatalf("%s: clock moved backwards", step.Name)
		}
		now = step.Now
		switch step.Event {
		case "response":
			s := step.decoded.AccountSnapshot
			switch {
			case s == nil:
				mode = "Legacy"
			case s.Revision > revision:
				revision, mode = s.Revision, "Incomplete"
				if s.Complete {
					mode = "Complete"
				}
				applyQuota(rows, s)
			}
		case "failure":
			mode = "Unavailable"
		case "advance", "resume": // re-evaluate retained clocks below
		default:
			t.Fatalf("unknown event %q", step.Event)
		}
		if mode != step.Expected.Mode || len(rows) != len(step.Expected.Rows) {
			t.Fatalf(
				"%s: %s, %d rows; want %s, %d",
				step.Name,
				mode,
				len(rows),
				step.Expected.Mode,
				len(step.Expected.Rows),
			)
		}
		for key, account := range rows {
			r := account.row
			got := expectedAccount{
				Label:       r.Label,
				Current:     r.Current,
				IsDefault:   r.IsDefault,
				Unavailable: r.Unavailable,
				Actions:     []string{},
				Windows:     make(map[string]expectedWindow),
			}
			if r.Identity.GetAccountKey() != "" && r.StoredAccountId != nil {
				got.Actions = append(got.Actions, scenario.StoredActions[*r.StoredAccountId]...)
			}
			for _, src := range r.Sources {
				got.Sources = append(got.Sources, src.Key+":"+src.Kind+":"+src.GetHost()+src.GetSeat())
			}
			for claim, w := range account.windows {
				got.Windows[claim] = displayWindow(w, now)
			}
			if want := step.Expected.Rows[key]; !reflect.DeepEqual(got, want) {
				t.Fatalf("%s/%s got %+v; want %+v", step.Name, key, got, want)
			}
		}
		t.Logf("%s @%d: %s, revision %d, %d rows matched", step.Name, now, mode, revision, len(rows))
	}
}

func checkUsageTransitions(t *testing.T, steps map[string]usageStep) {
	t.Helper()
	const maxKey = "claude/account/k1"
	partial := steps["refresh/omits-fable"]
	initial := steps["refresh/initial"].decoded.GetAccountSnapshot()
	update := partial.decoded.GetAccountSnapshot()
	if update.Complete || len(update.Rows[0].Windows) != 1 || update.Rows[0].Windows[0].Claim != "5h" ||
		!update.Rows[1].Unavailable ||
		!proto.Equal(initial, steps["refresh/late"].decoded.GetAccountSnapshot()) ||
		initial.Revision >= update.Revision {
		t.Fatalf("want partial refresh, source failure and late initial reply: %v", update)
	}
	for _, check := range []struct {
		name, event, freshness string
		age                    int64
	}{
		{"omits-fable", "response", "Fresh", 40}, {"offline", "failure", "Stale", 60},
		{"late", "response", "Stale", 70}, {"before-reset", "advance", "Stale", 119},
		{"at-reset", "advance", "Expired", 120}, {"after-reset", "advance", "Expired", 121},
		{"foreground", "resume", "Expired", 130}, {"recovery", "response", "Fresh", 0},
	} {
		s := steps["refresh/"+check.name]
		w := s.Expected.Rows[maxKey].Windows["7d_oi"]
		if s.Event != check.event || w.Freshness != check.freshness || w.Age == nil || *w.Age != check.age {
			t.Fatalf("%s: wrong event or Fable age/freshness: %v", check.name, w)
		}
		if check.freshness == "Expired" {
			if w.Percent != nil || w.Limited != nil {
				t.Fatalf("%s: expired value still active", check.name)
			}
		} else if w.Percent == nil || (check.name != "recovery" && *w.Percent != 21) {
			t.Fatalf("%s: missing or changed utilization", check.name)
		}
	}
	recovered := steps["refresh/recovery"].decoded.AccountSnapshot.Rows[0].Windows[1]
	if recovered.GetObservedAt() != 1800000115 || recovered.GetUtilizationObservedAt() != 1800000020 {
		t.Fatalf("status refresh redated utilization: %v", recovered)
	}
	t.Logf(
		"Fable 21%% retained from %d, reset %d; recovery keeps 5h sample from %d",
		initial.Rows[0].Windows[0].GetObservedAt(),
		initial.Rows[0].Windows[0].GetResetAt(),
		recovered.GetUtilizationObservedAt(),
	)
}

func checkUsageDocs(t *testing.T, scenarios []usageScenario, steps map[string]usageStep) {
	t.Helper()
	data, err := os.ReadFile("../../docs/usage.md")
	if err != nil {
		t.Fatal(err)
	}
	requireText := func(text string) {
		t.Helper()
		if !strings.Contains(string(data), text) {
			t.Errorf("usage.md missing %q", text)
		}
	}
	requireText("[shared replay](../" + replayPath + ")")
	for _, scenario := range scenarios {
		requireText("`" + scenario.Key + "`")
	}
	for _, example := range []struct {
		step, key, claim, text string
	}{
		{"mixed/accounts", "claude/account/k1", "5h", "Claude Max 5h 42%"},
		{"mixed/accounts", "claude/account/k1", "7d", "Claude Max 7d 30%"},
		{"mixed/accounts", "claude/account/k1", "7d_oi", "Claude Max Fable 7d_oi 21%"},
		{"mixed/accounts", "codex/account/k1", "primary", "Codex Work Primary 7d 36%"},
		{"mixed/accounts", "codex/account/k1", "secondary", "Codex Work Secondary 5h 12%"},
		{"native/before-traffic", "codex/source/n1", "primary", "Codex Account unknown host A Primary 18% Reset unknown"},
	} {
		row := steps[example.step].Expected.Rows[example.key]
		w := row.Windows[example.claim]
		provider, _, _ := strings.Cut(example.key, "/")
		label := strings.ToUpper(provider[:1]) + provider[1:] + " " + row.Label
		if strings.Contains(example.key, "/source/") {
			label += " host " + strings.Split(row.Sources[0], ":")[2]
		}
		text := fmt.Sprintf("%s %s %d%%", label, w.Label, *w.Percent)
		if w.Reset == "Reset unknown" {
			text += " Reset unknown"
		}
		if text != example.text {
			t.Errorf("replay example %q, want %q", text, example.text)
		}
		requireText(text)
		t.Log(text)
	}
}
