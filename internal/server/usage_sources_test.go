package server_test

import (
	"database/sql"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/gateway"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

const sourceNow int64 = 1800000000

type sourceFixture struct {
	path      string
	ledger    *ledger.Ledger
	store     *store.Store
	transport replayTransport
}

func newSourceFixture(t *testing.T) *sourceFixture {
	t.Helper()
	f := &sourceFixture{path: filepath.Join(t.TempDir(), "orrery.db")}
	pgtest.Seed(t, f.path)
	f.open(t)
	t.Cleanup(func() { f.close(t) })
	return f
}

func (f *sourceFixture) open(t *testing.T) {
	t.Helper()
	var err error
	f.store, err = store.Open(t.Context(), f.path)
	if err != nil {
		t.Fatal(err)
	}
	path := ledger.Path(f.path)
	f.ledger, err = ledger.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := server.New(
		server.Config{
			Logins:   []string{allowedLogin},
			Tmux:     newTmuxClient(t),
			Push:     newPushStore(t),
			Ledger:   ledger.NewReader(path),
			Sessions: store.NewReader(f.path),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	f.transport = replayTransport{handler}
}

func (f *sourceFixture) close(t *testing.T) {
	t.Helper()
	if err := f.ledger.Close(); err != nil {
		t.Error(err)
	}
	if err := f.store.Close(); err != nil {
		t.Error(err)
	}
}

func (f *sourceFixture) request(t *testing.T, opts ...connect.ClientOption) (*v1.UsageReadingsResponse, error) {
	t.Helper()
	usage := orreryv1connect.NewUsageClient(f.transport, "http://fixture.invalid", opts...)
	req := connect.NewRequest(&v1.UsageReadingsRequest{})
	req.Header().Set(server.HeaderLogin, allowedLogin)
	req.Header().Set(server.HeaderClient, client)
	result, err := usage.Readings(t.Context(), req)
	if err != nil {
		return nil, err
	}
	return result.Msg, nil
}

func (f *sourceFixture) read(t *testing.T) *v1.UsageReadingsResponse {
	t.Helper()
	binary, err := f.request(t)
	if err != nil {
		t.Fatal(err)
	}
	json, err := f.request(t, connect.WithProtoJSON())
	if err != nil || !proto.Equal(binary, json) {
		t.Fatalf("binary %v JSON %v err %v", binary, json, err)
	}
	if s := binary.AccountSnapshot; s == nil || !s.Complete || s.Revision == 0 || len(s.Removals) != 0 {
		t.Fatalf("incomplete snapshot %v", s)
	}
	return binary
}

func (f *sourceFixture) add(t *testing.T, id, label, provider string) {
	t.Helper()
	if _, err := f.store.AddAccount(
		t.Context(),
		store.NewAccount{ID: id, Name: label, Provider: provider, Created: 1},
	); err != nil {
		t.Fatal(err)
	}
}

func (f *sourceFixture) setDefault(t *testing.T, id string) {
	t.Helper()
	if err := f.store.SetDefault(t.Context(), id); err != nil {
		t.Fatal(err)
	}
}

func (f *sourceFixture) gateway(t *testing.T, source ledger.Attribution, at int64, name, value string, reset int64) {
	t.Helper()
	h := make(http.Header)
	prefix := "anthropic-ratelimit-unified-" + name + "-"
	if value == "rejected" || value == "withdrawn" {
		h.Set(prefix+"status", value)
	} else {
		h.Set(prefix+"utilization", value)
	}
	if reset != 0 {
		h.Set(prefix+"reset", strconv.FormatInt(reset, 10))
	}
	claims := gateway.UnifiedClaims(h, at)
	if len(claims) != 1 || claims[0].Name != name {
		t.Fatalf("headers: %+v", claims)
	}
	c := &claims[0]
	c.Provider, c.Slot = ledger.ProviderClaude, name
	if c.Utilization != nil {
		c.StaleAt = new(sourceNow + 60)
	}
	if name == "5h" {
		c.DurationSeconds = new(int64(18000))
		if c.Utilization != nil {
			c.Limited = new(false)
		}
	} else {
		c.DurationSeconds = new(int64(604800))
	}
	ctx := t.Context()
	id, err := f.ledger.Start(
		ctx,
		ledger.Start{
			Source:        source,
			Seat:          source.Seat,
			Account:       source.StoredAccountID,
			CallerAccount: "caller",
			StartedAt:     at - 1,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.ledger.Finish(
		ctx,
		id,
		ledger.Finish{
			CompletedAt:       at,
			ResolvedModel:     "same",
			Claims:            claims,
			InputTokens:       2,
			BilledCostNanoUSD: new(int64(3)),
			ListCostNanoUSD:   new(int64(5)),
		},
	); err != nil {
		t.Fatal(err)
	}
}

func (f *sourceFixture) native(
	t *testing.T,
	host, id, slot string,
	age, duration, reset, stale int64,
	fraction float64,
) {
	t.Helper()
	event := session.RateLimit{Slot: slot, Kind: "codex-" + slot, Utilization: new(fraction)}
	if id != "" {
		event.QuotaKey = session.CodexQuotaKey(id, "workspace")
	}
	if duration != 0 {
		event.DurationSeconds = new(duration)
	}
	c := ledger.NativeClaim(host, event)
	if id != "" {
		c.Source.StoredAccountID, c.Source.StoredKind = id, ledger.StoredSubscription
	}
	if reset != 0 {
		c.Reset = new(sourceNow + reset)
	}
	if stale != 0 {
		c.StaleAt = new(sourceNow + stale)
	}
	if err := f.ledger.RecordCodexLimit(t.Context(), ledger.CodexAccount(host), sourceNow-age, c); err != nil {
		t.Fatal(err)
	}
}

func (f *sourceFixture) mixed(t *testing.T) {
	t.Helper()
	f.add(t, "s1", "Max", "anthropic")
	f.add(t, "s2", "Work", "openai")
	f.add(t, "s3", "Work", "openai")
	f.setDefault(t, "s1")
	src := ledger.Attribution{
		Kind:            ledger.SourceGateway,
		Seat:            "S",
		StoredAccountID: "s1",
		StoredKind:      ledger.StoredSubscription,
	}
	f.gateway(t, src, sourceNow-20, "7d_oi", "0.21", sourceNow+180)
	f.gateway(t, src, sourceNow-15, "7d", "0.3", sourceNow+300)
	f.gateway(t, src, sourceNow-10, "5h", "0.42", sourceNow+90)
	f.native(t, "A", "s3", "secondary", 50, 604800, 480, 60, .07)
	f.native(t, "A", "", "primary", 40, 0, 0, 0, .18)
	f.native(t, "A", "s2", "primary", 30, 604800, 660, 60, .36)
	f.native(t, "A", "s3", "primary", 10, 18000, 45, 40, .04)
	f.native(t, "B", "s2", "secondary", 5, 18000, 50, 40, .12)
}

// Map only opaque IDs in the actual response. Assert the binding before replacing a key;
// in particular, the two Work accounts must not be assigned by label or by window values.
func fixtureKeys(t *testing.T, scenario string, snapshot *v1.UsageAccountSnapshot) {
	t.Helper()
	periods := map[string]string{
		"1800000090": "h",
		"1800000300": "w",
		"1800000180": "f",
		"1800000660": "p",
		"1800000050": "q",
		"1800000045": "r",
		"1800000480": "s",
	}
	seen := make(map[string]bool)
	for _, row := range snapshot.Rows {
		identity := row.Identity
		if row.Current != nil || seen[quotaKey(identity)] {
			t.Fatalf("invented current or repeated scope: %v", row)
		}
		seen[quotaKey(identity)] = true
		id := row.GetStoredAccountId()
		switch id {
		case "s1":
			if !strings.HasPrefix(identity.GetAccountKey(), "stored:") {
				t.Fatalf("missing subscription identity %v", row)
			}
			identity.Key = &v1.UsageAccountSnapshot_Identity_AccountKey{AccountKey: "k1"}
		case "s2", "s3":
			if identity.GetAccountKey() != string(session.CodexQuotaKey(id, "workspace")) {
				t.Fatalf("wrong verified key %v", row)
			}
			identity.Key = &v1.UsageAccountSnapshot_Identity_AccountKey{
				AccountKey: map[string]string{"s2": "k1", "s3": "k2"}[id],
			}
		case "":
			if len(row.Sources) != 1 || row.Sources[0].Key != identity.GetSourceKey() {
				t.Fatalf("ambiguous path %v", row)
			}
		default:
			t.Fatalf("unexpected link %v", row)
		}
		for _, src := range row.Sources {
			if !strings.HasPrefix(src.Key, "source:") {
				t.Fatalf("unsafe source %v", src)
			}
			switch {
			case src.GetSeat() == "S":
				src.Key = "g1"
			case src.GetHost() == "B":
				src.Key = "n2"
			case id == "" && scenario == "mixed":
				src.Key = "n3"
			case src.GetHost() == "A":
				src.Key = "n1"
			default:
				t.Fatalf("unknown path %v", src)
			}
			if id == "" {
				identity.Key = &v1.UsageAccountSnapshot_Identity_SourceKey{SourceKey: src.Key}
			}
		}
		slices.SortFunc(
			row.Sources,
			func(a, b *v1.UsageAccountSnapshot_Source) int { return strings.Compare(a.Key, b.Key) },
		)
		used := make(map[string]bool)
		for _, window := range row.Windows {
			if used[window.Claim] {
				t.Fatalf("duplicate slot %v", row)
			}
			used[window.Claim] = true
			if window.PeriodKey != nil {
				window.PeriodKey = new(periods[*window.PeriodKey])
			}
		}
	}
}

func checkSourceWire(t *testing.T, fixture usageScenario) {
	t.Helper()
	f := newSourceFixture(t)
	switch fixture.Key {
	case "native":
		f.native(t, "A", "", "primary", 40, 0, 0, 0, .18)
		f.native(t, "B", "", "primary", 20, 0, 0, 0, .09)
	case "mixed":
		f.mixed(t)
	}
	f.close(t)
	f.open(t)
	for i := range fixture.Steps {
		step := &fixture.Steps[i]
		if step.Name == "default-switch" {
			f.setDefault(t, "s2")
		}
		actual := f.read(t)
		// Exercise R1's second serialization and decoder with the real handler output,
		// not the sample response embedded alongside the display expectations.
		data, err := proto.Marshal(actual)
		if err != nil {
			t.Fatal(err)
		}
		roundTripUsage(t, usageStep{Event: "response", Name: step.Name, decoded: actual, Binary: data})
		step.decoded = actual
		fixtureKeys(t, fixture.Key, actual.AccountSnapshot)
		for k, expected := range step.Expected.Rows {
			// No current-login feed. Asserted absent above, separately from default.
			expected.Current = nil
			step.Expected.Rows[k] = expected
		}
	}
	checkUsageScenario(t, fixture)
	if fixture.Key == "mixed" {
		t.Log(
			"mixed Connect binary + ProtoJSON matched replay.json: Max 5h 42%, 7d 30%, Fable 21%; Work A+B weekly primary 36%, 5h secondary 12%; other Work A 5h 4%, weekly 7%; unknown A 18%; default s1 -> s2. Current unsupported and absent; second Work uses synthetic s3 for its label, no fixture actions.",
		)
	} else {
		t.Log(
			"native Connect binary + ProtoJSON matched replay.json before traffic: unknown A primary 18% age 40, B 9% age 20, reset unknown, no actions",
		)
	}
}

func TestUsageSourcesAPI(t *testing.T) {
	t.Run("SharedWire", func(t *testing.T) {
		n := 0
		for _, scenario := range loadUsageReplay(t) {
			if scenario.Key == "native" || scenario.Key == "mixed" {
				checkSourceWire(t, scenario)
				n++
			}
		}
		if n != 2 {
			t.Fatal("missing native or mixed replay")
		}
	})
	t.Run("LegacyUnknown", func(t *testing.T) {
		f := newSourceFixture(t)
		f.add(t, "paid", "Paid", "openai")
		f.setDefault(t, "paid")
		db, err := sql.Open("sqlite3", ledger.Path(f.path))
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}()
		if _, err = db.ExecContext(
			t.Context(),
			`INSERT INTO limit_readings(account,claim,status,utilization,observed_at,request_id) VALUES ('paid','5h','allowed',0.2,10,9),('codex-native:A','codex-primary-300m','',0,20,0)`,
		); err != nil {
			t.Fatal(err)
		}
		before := f.read(t)
		if len(before.Readings) != 2 || len(before.AccountSnapshot.Rows) != 2 {
			t.Fatalf("legacy projection %v", before)
		}
		f.native(t, "A", "", "primary", 20, 18000, 0, 0, .4)
		f.gateway(
			t,
			ledger.Attribution{
				Kind:            ledger.SourceGateway,
				Seat:            "shared",
				StoredKind:      ledger.StoredBilled,
				StoredAccountID: "paid",
			},
			40,
			"5h",
			"0.3",
			0,
		)
		f.close(t)
		f.open(t)
		actual := f.read(t)
		rows := make(map[string]replayAccount)
		applyQuota(rows, actual.AccountSnapshot)
		if len(rows) != 3 || len(actual.AccountSnapshot.Rows) != 3 {
			t.Fatalf("missing or duplicate legacy rows: %v", actual)
		}
		fractions := []float64{}
		for _, r := range rows {
			if r.row.Identity.GetSourceKey() == "" || r.row.StoredAccountId != nil || r.row.IsDefault != nil ||
				r.row.Current != nil ||
				r.row.Label != "Account unknown" ||
				len(r.windows) != 1 {
				t.Fatalf("unsafe legacy link %v", r.row)
			}
			for _, w := range r.windows {
				fractions = append(fractions, *w.Utilization)
			}
		}
		slices.Sort(fractions)
		if !slices.Equal(fractions, []float64{.2, .3, .4}) {
			t.Fatalf("legacy values: %v", fractions)
		}
		t.Log(
			"legacy gateway 20%, shared billed path 30%, native A 40%: separate actionless unknown sources; no relabel by default or duplicate from field 1",
		)
	})
	t.Run("CrossSourceMerge", func(t *testing.T) {
		f := newSourceFixture(t)
		ctx := t.Context()
		if err := f.store.ReplaceRoutes(ctx, billedRegistry("metered")); err != nil {
			t.Fatal(err)
		}
		addBilled := func(id string) {
			t.Helper()
			if _, err := f.store.AddAccount(
				ctx,
				store.NewAccount{ID: id, Name: "Work", Provider: "openai", Seat: billedMeteredSeat, Created: 1},
			); err != nil {
				t.Fatal(err)
			}
		}
		addBilled("original")
		key := session.CodexQuotaKey("sample", "workspace")
		push := ledger.NativeClaim(
			"A",
			session.RateLimit{QuotaKey: key, Kind: "codex-primary", Slot: "primary", Utilization: new(.18)},
		)
		if err := f.ledger.RecordCodexLimit(ctx, ledger.CodexAccount("A"), 10, push); err != nil {
			t.Fatal(err)
		}
		usage := session.Usage{ThreadID: "independent-thread", QuotaKey: key, InputTokens: 7}
		start := ledger.NativeStart("B", ledger.Start{StartedAt: 12}, usage)
		if err := f.ledger.RecordCodex(ctx, start, usage); err != nil {
			t.Fatal(err)
		}
		report := func(src ledger.Attribution, at int64, used string) {
			t.Helper()
			headers := make(http.Header)
			headers.Set("X-Codex-Primary-Used-Percent", used)
			headers.Set("X-Codex-Primary-Reset-At", "100")
			claims := gateway.UnifiedClaims(headers, at)
			if len(claims) != 1 {
				t.Fatal(claims)
			}
			claims[0].Slot, claims[0].Provider = "primary", ledger.ProviderCodex
			id, err := f.ledger.Start(
				ctx,
				ledger.Start{Account: src.StoredAccountID, Seat: src.Seat, Source: src, StartedAt: at},
			)
			if err != nil {
				t.Fatal(err)
			}
			if err = f.ledger.Finish(
				ctx,
				id,
				ledger.Finish{
					CompletedAt:       at,
					Claims:            claims,
					InputTokens:       2,
					ListCostNanoUSD:   new(int64(10)),
					BilledCostNanoUSD: new(int64(6)),
				},
			); err != nil {
				t.Fatal(err)
			}
		}
		src := ledger.Attribution{
			Kind:            ledger.SourceGateway,
			Provider:        ledger.ProviderCodex,
			QuotaKey:        key,
			Seat:            billedMeteredSeat,
			StoredKind:      ledger.StoredBilled,
			StoredAccountID: "original",
		}
		report(src, 20, "36")
		f.close(t)
		f.open(t)
		if err := f.ledger.RecordCodex(ctx, start, usage); err != nil {
			t.Fatal(err)
		}
		first := f.read(t)
		rows := first.AccountSnapshot.Rows
		if len(first.Readings) != 2 || len(rows) != 1 || len(rows[0].Sources) != 3 ||
			rows[0].GetStoredAccountId() != "original" ||
			len(rows[0].Windows) != 1 ||
			rows[0].Windows[0].GetUtilization() != .36 {
			t.Fatalf("verified merge %v", first)
		}
		if err := f.store.RemoveAccount(ctx, "original"); err != nil {
			t.Fatal(err)
		}
		addBilled("next")
		src.QuotaKey, src.StoredAccountID = "", "next"
		report(src, 30, "75")
		after := f.read(t).AccountSnapshot
		if len(after.Rows) != 2 {
			t.Fatal(after)
		}
		for _, row := range after.Rows {
			want := .75
			if row.Identity.GetAccountKey() == string(key) {
				want = .36
			} else if row.Identity.GetSourceKey() == "" {
				t.Fatal(row)
			}
			if row.StoredAccountId != nil || row.IsDefault != nil || len(row.Windows) != 1 ||
				row.Windows[0].GetUtilization() != want {
				t.Fatalf("reassigned seat inherited history %v", row)
			}
		}
		reader := ledger.NewReader(ledger.Path(f.path))
		totals, err := reader.ModelSessionTotals(ctx, 1, 31)
		if err != nil {
			t.Fatal(err)
		}
		var sum ledger.ModelTotal
		for _, row := range totals {
			sum.Add(row.ModelTotal)
		}
		if sum.Requests != 3 || sum.InputTokens != 11 || sum.BilledCostNanoUSD != 12 || sum.ListCostNanoUSD != 20 ||
			sum.UnpricedRequests != 1 ||
			sum.UnbilledRequests != 1 {
			t.Fatal(sum)
		}
		t.Log(
			"Connect binary + JSON: A native 18%, B native advance and gateway 36% -> one 36% window, 3 paths; reassigned seat 75% separate, no links transferred; confirmed distinct requests=3 tokens=11 billed=12 list=20 nanoUSD (1 native unpriced/unbilled); replay +0",
		)
	})
	t.Run("RevisionAndRemoval", func(t *testing.T) {
		f := newSourceFixture(t)
		ctx := t.Context()
		empty := f.read(t).AccountSnapshot
		if len(empty.Rows) != 0 {
			t.Fatal(empty)
		}
		f.add(t, "s1", "Max", "claude")
		source := ledger.Attribution{
			Kind:            ledger.SourceGateway,
			Seat:            "S",
			StoredAccountID: "s1",
			StoredKind:      ledger.StoredSubscription,
		}
		f.gateway(t, source, 10, "5h", "0.42", 100)
		first := f.read(t).AccountSnapshot
		if first.Revision <= empty.Revision || len(first.Rows) != 1 || first.Rows[0].GetStoredAccountId() != "s1" {
			t.Fatal(first)
		}
		if _, err := f.store.RenameAccount(ctx, "s1", "Renamed"); err != nil {
			t.Fatal(err)
		}
		renamed := f.read(t).AccountSnapshot
		if renamed.Revision <= first.Revision || renamed.Rows[0].Label != "Renamed" ||
			!proto.Equal(first.Rows[0].Identity, renamed.Rows[0].Identity) {
			t.Fatal(renamed)
		}
		if err := f.store.RemoveAccount(ctx, "s1"); err != nil {
			t.Fatal(err)
		}
		removed := f.read(t)
		if removed.AccountSnapshot.Revision <= renamed.Revision || len(removed.AccountSnapshot.Rows) != 0 ||
			len(removed.Readings) != 1 {
			t.Fatalf("not removed or altered routing: %v", removed)
		}
		f.close(t)
		f.open(t)
		if !proto.Equal(removed, f.read(t)) {
			t.Fatal("restart changed revision or restored deleted row")
		}
		f.add(t, "replacement", "Renamed", "claude")
		f.setDefault(t, "replacement")
		f.gateway(t, source, 9, "5h", "0.99", 100)
		after := f.read(t).AccountSnapshot
		if after.Revision <= removed.AccountSnapshot.Revision || len(after.Rows) != 0 {
			t.Fatalf("transferred history %v", after)
		}
		t.Logf(
			"durable revisions: empty=%d linked=%d metadata-only rename=%d authoritative empty=%d restart same, new default plus old replay=%d still empty, field 1 retained",
			empty.Revision,
			first.Revision,
			renamed.Revision,
			removed.AccountSnapshot.Revision,
			after.Revision,
		)
	})
	t.Run("RetentionAndExpiry", func(t *testing.T) {
		f := newSourceFixture(t)
		src := ledger.Attribution{Kind: ledger.SourceGateway, Seat: "S"}
		f.gateway(t, src, sourceNow-10, "5h", "0.42", sourceNow+100)
		f.gateway(t, src, sourceNow, "5h", "rejected", 0)
		f.gateway(t, src, sourceNow-5, "5h", "0.9", sourceNow+100)
		w := f.read(t).AccountSnapshot.Rows[0].Windows[0]
		fresh, stale, expired := displayWindow(
			w,
			sourceNow,
		), displayWindow(
			w,
			sourceNow+60,
		), displayWindow(
			w,
			sourceNow+100,
		)
		if w.GetObservedAt() != sourceNow || w.GetUtilizationObservedAt() != sourceNow-10 || *fresh.Percent != 42 ||
			*fresh.Age != 10 ||
			*fresh.Status != "rejected" ||
			fresh.Freshness != "Fresh" ||
			stale.Freshness != "Stale" ||
			*stale.Age != 70 ||
			expired.Reset != "Expired" ||
			expired.Percent != nil ||
			expired.Limited != nil ||
			expired.Status != nil {
			t.Fatalf("retained window %v: %+v %+v %+v", w, fresh, stale, expired)
		}
		f.gateway(t, src, sourceNow+1, "5h", "rejected", sourceNow+200)
		replacement := f.read(t).AccountSnapshot.Rows[0].Windows[0]
		if replacement.Utilization != nil || replacement.Limited != nil || replacement.ResetAt == nil ||
			*replacement.ResetAt != sourceNow+200 {
			t.Fatalf("period inherited %v", replacement)
		}
		t.Log(
			"42% retained age 10 on rejected refresh, older 90% rejected, stale at equality age 70; expired at reset equality with no status/limit/value; new period has no inherited percentage",
		)
	})
	t.Run("PeriodFence", func(t *testing.T) {
		f := newSourceFixture(t)
		src := ledger.Attribution{Kind: ledger.SourceGateway, Seat: "S"}
		f.gateway(t, src, 10, "5h", "0.42", 100)
		f.gateway(t, src, 20, "5h", "withdrawn", 100)
		f.close(t)
		f.open(t)
		f.gateway(t, src, 19, "5h", "0.91", 0)
		f.gateway(t, src, 20, "5h", "0.99", 100)
		dropped := f.read(t).AccountSnapshot
		if len(dropped.Rows) != 1 || len(dropped.Rows[0].Windows) != 0 {
			t.Fatalf("withdrawn period revived: %v", dropped)
		}
		f.gateway(t, src, 21, "5h", "0.11", 200)
		f.gateway(t, src, 22, "5h", "withdrawn", 100)
		f.gateway(t, src, 23, "5h", "0.9", 100)
		next := f.read(t).AccountSnapshot
		windows := next.Rows[0].Windows
		if next.Revision <= dropped.Revision || len(windows) != 1 || windows[0].GetUtilization() != .11 ||
			windows[0].GetResetAt() != 200 {
			t.Fatalf("stale period replaced current: %v", next)
		}
		t.Log(
			"withdrawn period 100 fenced across restart, partial and tied replays; late withdrawal and stale sample for 100 left replacement 200 at 11%",
		)
	})
	t.Run("Unavailable", func(t *testing.T) {
		f := newSourceFixture(t)
		f.native(t, "A", "", "primary", 1, 0, 0, 0, .18)
		if len(f.read(t).AccountSnapshot.Rows) != 1 {
			t.Fatal("missing first observation")
		}
		db, err := pgtest.Open(t, f.path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(t.Context(), `DROP TABLE usage_account_revision`); err != nil {
			t.Fatal(err)
		}
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
		if reply, err := f.request(t); connect.CodeOf(err) != connect.CodeUnavailable || reply != nil {
			t.Fatalf("partial failure published %v %v", reply, err)
		}
	})
}
