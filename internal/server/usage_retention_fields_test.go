package server_test

import (
	"path/filepath"
	"strconv"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/ledger"
)

func TestUsageRetentionFieldReadings(t *testing.T) {
	const ten int64 = 10 * 3600
	const reset = ten + 600
	const next = reset + 600
	for _, writer := range []string{"UnifiedClaims and Finish", "native push"} {
		t.Run(writer, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "ledger.db")
			account, name := readingsAccountB, "7d_oi"
			native := writer == "native push"
			if native {
				account, name = ledger.CodexAccount("invented"), "codex-primary-300m"
			}
			usage := usageSpendClient(t, newSpendHandler(t, ledger.NewReader(path)))
			check := func(label string, at int64, claim ledger.Claim, want *orreryv1.UsageReading) {
				t.Helper()
				claim.Name = name
				if native {
					pushFieldLimit(t, path, account, at, claim)
				} else {
					// Exercise the real header parser: unreadable companion fields must not mask the good one.
					fields := map[string]string{
						name + "-status":      claim.Status,
						name + "-utilization": "NaN",
						name + "-reset":       "yesterday",
					}
					if claim.Utilization != nil {
						fields[name+"-utilization"] = strconv.FormatFloat(*claim.Utilization, 'g', -1, 64)
					}
					if claim.Reset != nil {
						fields[name+"-reset"] = strconv.FormatInt(*claim.Reset, 10)
					}
					finishRetentionHeaders(t, path, account, at, fields)
				}
				got, err := usage.Readings(t.Context(), connect.NewRequest(&orreryv1.UsageReadingsRequest{}))
				if err != nil {
					t.Fatal(err)
				}
				rows := got.Msg.GetReadings()
				t.Logf("%s at=%d API: %v", label, at, rows)
				want.Account, want.Claim = account, name
				if len(rows) != 1 || !proto.Equal(rows[0], want) {
					t.Fatalf("want sole API row %v", want)
				}
			}
			seen := &orreryv1.UsageReading{Utilization: new(0.21), Reset_: new(reset), Status: "allowed", Observed: ten}
			check("10:00", ten, readingClaim(name, 0.21, reset), seen)
			seen.Status = "rejected"
			check("10:05 rejection, age 300s", ten+300, ledger.Claim{Status: "rejected"}, seen)
			check("late 10:03", ten+180, readingClaim(name, 0.1, reset), seen)
			check("empty", ten+500, ledger.Claim{}, seen)
			seen.Utilization, seen.Observed = new(0.35), ten+310
			check("utilization without reset or status", ten+310, ledger.Claim{Utilization: new(0.35)}, seen)
			boundary := &orreryv1.UsageReading{Reset_: new(next), Observed: ten + 320}
			check("reset only, no capacity", ten+320, ledger.Claim{Reset: new(next)}, boundary)
			check("stale period", ten+330, readingClaim(name, 0.9, reset), boundary)
			check(
				"valid zero",
				ten+340,
				ledger.Claim{Utilization: new(0.0), Status: "allowed"},
				&orreryv1.UsageReading{
					Utilization: new(0.0),
					Status:      "allowed",
					Reset_:      new(next),
					Observed:    ten + 340,
				},
			)
			unknown := &orreryv1.UsageReading{Status: "rejected", Observed: next}
			check("expiry, reset unknown", next, ledger.Claim{Status: "rejected"}, unknown)
			check("no unproven reset", next+1, ledger.Claim{Reset: new(next + 600)}, unknown)
		})
	}
}

func pushFieldLimit(t *testing.T, path, account string, at int64, claim ledger.Claim) {
	t.Helper()
	l, err := ledger.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	err = l.RecordCodexLimit(t.Context(), account, at, claim)
	if closeErr := l.Close(); closeErr != nil {
		t.Error(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
}
