package enginehost

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/contracttext"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// stageChecksQualityBar is the Quality Bar line a contract's checks carry verbatim.
const stageChecksQualityBar = "Quality Bar: " + contracttext.QualityBar

// stageChecksWithoutBar returns checks whose writer did not type the Quality Bar line verbatim: one whose line differs
// from the verbatim line by one character, one with a trailing space, and checks without the line. The engine gives each
// the verbatim line in place of the copy, so each is stored as stageChecksStored.
func stageChecksWithoutBar() []struct {
	name   string
	checks string
} {
	return []struct {
		name   string
		checks string
	}{
		{name: "one character off", checks: "go test ./...\n" + strings.TrimSuffix(stageChecksQualityBar, ".") + ";"},
		{name: "trailing space", checks: "go test ./...\n" + stageChecksQualityBar + " "},
		{name: "line missing", checks: "go test ./..."},
	}
}

// stageChecksStored is the checks every case of stageChecksWithoutBar is stored with.
const stageChecksStored = "go test ./...\n" + stageChecksQualityBar

// stageChecksPropose proposes body with decisions.
func stageChecksPropose(
	t *testing.T,
	server contractTestServer,
	body *v1.EpicContract,
	decisions []*v1.ContractDecision,
) ([]string, error) {
	t.Helper()
	call := connect.NewRequest(&v1.ProposeContractRequest{
		Id:        body.GetId(),
		Contract:  body,
		Decisions: decisions,
		Words:     contractTestWords,
	})
	headlessCaller(call.Header())
	reply, err := server.contracts.ProposeContract(t.Context(), call)
	if err != nil {
		return nil, err
	}
	return reply.Msg.GetWarnings(), nil
}

// stageChecksRevise revises the contract of the Contracts tests to body with decisions. It proposes the default
// contract first, so that the revise has a version to write over; the server it runs on must hold no contract yet.
func stageChecksRevise(
	t *testing.T,
	server contractTestServer,
	body *v1.EpicContract,
	decisions []*v1.ContractDecision,
) ([]string, error) {
	t.Helper()
	if _, err := proposeContract(t, server.contracts, headlessCaller, contractTestBody(server.repo),
		contractTestDecisions()); err != nil {
		t.Fatalf("seed ProposeContract: %v", err)
	}
	call := connect.NewRequest(&v1.ReviseContractRequest{
		Id:        body.GetId(),
		Contract:  body,
		Decisions: decisions,
		Words:     contractTestReviseWords,
	})
	headlessCaller(call.Header())
	reply, err := server.contracts.ReviseContract(t.Context(), call)
	if err != nil {
		return nil, err
	}
	return reply.Msg.GetWarnings(), nil
}

// stageChecksGetenv returns the environment of a machine whose XDG_CONFIG_HOME is xdg and whose other variables are the
// Contracts tests'.
func stageChecksGetenv(xdg string) func(string) string {
	return func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return xdg
		}
		return epicTestGetenv(key)
	}
}

// stageChecksServer serves the Contracts of the tests with getenv, over a fresh store, with the headless session
// seeded.
func stageChecksServer(t *testing.T, getenv func(string) string) contractTestServer {
	t.Helper()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	return startContractServer(t, st, &Contracts{
		Store: st, Now: contractTestAt, Getenv: getenv, OriginHead: contractTestOriginHead,
	})
}

// longContract keeps every section of a complete contract and adds detail well beyond the old warning thresholds.
func longContract(repo string) *v1.EpicContract {
	body := contractTestBody(repo)
	for i := range 200 {
		body.Exclusions = append(body.Exclusions, fmt.Sprintf("Synthetic exclusion %d.", i))
	}
	return body
}

// TestContractStageChecksProposeWritesTheQualityBar checks that a propose whose checks lack the Quality Bar line, or
// carry it differing by one character or with a trailing space, is stored with the verbatim line in place of the copy.
func TestContractStageChecksProposeWritesTheQualityBar(t *testing.T) {
	t.Parallel()
	for _, tc := range stageChecksWithoutBar() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := stageChecksServer(t, epicTestGetenv)
			body := contractTestBody(server.repo)
			body.Checks = tc.checks

			got, err := proposeContract(t, server.contracts, headlessCaller, body, contractTestDecisions())
			if err != nil {
				t.Fatalf("ProposeContract: %v", err)
			}
			if checks := got.GetVersions()[0].GetContract().GetChecks(); checks != stageChecksStored {
				t.Errorf("stored checks = %q, want %q", checks, stageChecksStored)
			}
		})
	}
}

// TestContractStageChecksReviseWritesTheQualityBar checks that a revise whose checks lack the Quality Bar line, or carry
// it differing by one character or with a trailing space, is stored as version 2 with the verbatim line, and that its
// checks then read as unchanged from version 1, which carried the line.
func TestContractStageChecksReviseWritesTheQualityBar(t *testing.T) {
	t.Parallel()
	for _, tc := range stageChecksWithoutBar() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := stageChecksServer(t, epicTestGetenv)
			if _, err := proposeContract(t, server.contracts, headlessCaller, contractTestBody(server.repo),
				contractTestDecisions()); err != nil {
				t.Fatalf("seed ProposeContract: %v", err)
			}
			req := reviseRequest(server.repo)
			req.Contract.Checks = tc.checks

			got, err := reviseContract(t.Context(), server.contracts, headlessCaller, req)
			if err != nil {
				t.Fatalf("ReviseContract: %v", err)
			}
			second := got.GetVersions()[1]
			if checks := second.GetContract().GetChecks(); checks != stageChecksStored {
				t.Errorf("stored checks of version 2 = %q, want %q", checks, stageChecksStored)
			}
			if slices.Contains(second.GetChangedSections(), "checks") {
				t.Errorf("changed sections of version 2 = %v, want checks unchanged", second.GetChangedSections())
			}
		})
	}
}

func TestContractStageChecksIgnoresRetiredSettings(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	dir := filepath.Join(xdg, "orrery")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	const obsolete = "[contract]\nwarn_lines = 0\nstrong_warn_lines = -1\n"
	if err := os.WriteFile(filepath.Join(dir, "settings.toml"), []byte(obsolete), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	server := stageChecksServer(t, stageChecksGetenv(xdg))
	warnings, err := stageChecksRevise(t, server, longContract(server.repo), contractTestDecisions())
	if err != nil || len(warnings) != 0 {
		t.Fatalf("propose then revise with obsolete settings: warnings %q, error %v", warnings, err)
	}
}

func TestContractStageChecksLongContractIsStoredWithoutWarnings(t *testing.T) {
	t.Parallel()
	t.Run("propose", func(t *testing.T) {
		t.Parallel()
		server := stageChecksServer(t, epicTestGetenv)
		body := longContract(server.repo)

		warnings, err := stageChecksPropose(t, server, body, contractTestDecisions())
		if err != nil {
			t.Fatalf("ProposeContract refused a long contract: %v", err)
		}
		if len(warnings) != 0 {
			t.Errorf("long contract warnings = %q, want none", warnings)
		}
		got, err := server.contracts.GetContract(
			t.Context(), connect.NewRequest(&v1.GetContractRequest{Id: epicServiceID}))
		if err != nil {
			t.Fatalf("GetContract: %v", err)
		}
		want := wantStoredContract(body, contractTestDecisions(), contractTestHeadless)
		wantProposedDetails(want)
		if !proto.Equal(got.Msg.GetContract(), want) {
			t.Errorf("GetContract after a long propose = %v, want %v", got.Msg.GetContract(), want)
		}
	})

	t.Run("revise", func(t *testing.T) {
		t.Parallel()
		server := stageChecksServer(t, epicTestGetenv)
		body := longContract(server.repo)

		warnings, err := stageChecksRevise(t, server, body, contractTestDecisions())
		if err != nil {
			t.Fatalf("ReviseContract refused a long contract: %v", err)
		}
		if len(warnings) != 0 {
			t.Errorf("long contract warnings = %q, want none", warnings)
		}
		got, err := server.contracts.GetContract(
			t.Context(), connect.NewRequest(&v1.GetContractRequest{Id: epicServiceID}))
		if err != nil {
			t.Fatalf("GetContract after revise: %v", err)
		}
		versions := got.Msg.GetContract().GetVersions()
		if len(versions) != 2 {
			t.Fatalf("contract holds %d versions after the revise, want 2", len(versions))
		}
		if stored := versions[1].GetContract(); !proto.Equal(stored, body) {
			t.Errorf("version 2 body = %v, want the long contract %v", stored, body)
		}
	})
}
