package enginehost

import (
	"context"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// These tests check the upkeep seam: an upkeep contract is checked with the propose checks and the release line, it
// is accepted under the owner's upkeep authorization at origin's head and its epic is created and recorded, and no
// RPC accepts a contract under that authorization. The authorization's words are upkeepDriverWords, and the failure
// items the upkeep epic fixes are recorded in the test's store under epicServiceID, the epic of the repository the
// test makes.

// upkeepDriverWords are the owner's words the upkeep authorization was granted with.
const upkeepDriverWords = "Synthetic upkeep authorization words."

// upkeepDriverAuthorization is the id of the upkeep authorization the tests start upkeep epics under.
const upkeepDriverAuthorization int64 = 1

// upkeepDriverSeedEpic stores epicServiceID as an accepted epic of repo, so the repository has an epic to take its id
// prefix from, and no contract holds it. It fails the test on error.
func upkeepDriverSeedEpic(t *testing.T, st *store.Store, repo string) {
	t.Helper()
	upkeepDriverEpic(t, st, repo, epicServiceID)
}

// upkeepDriverEpic stores id as an accepted epic of repo, with no contract. It fails the test on error.
func upkeepDriverEpic(t *testing.T, st *store.Store, repo, id string) {
	t.Helper()
	created := time.Unix(contractEpicAt, 0)
	if err := st.CreateEpic(t.Context(), store.EpicRow{
		ID: id, Repository: repo, Title: "Epic service", Phase: epicPhaseAccepted, Created: created, Changed: created,
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", id, err)
	}
}

// upkeepDriverEpics returns the UpkeepEpics of a repository whose origin's head is the repository's HEAD: the
// configuration the Contracts and Epics services are served with, over st, with fixedSteering.
func upkeepDriverEpics(t *testing.T, st *store.Store, repo string) *UpkeepEpics {
	t.Helper()
	base := epicTestBase(repo)
	contracts := &Contracts{
		Store: st, Now: contractTestAt, Getenv: epicTestGetenv,
		OriginHead: func(context.Context, string) (string, error) { return base, nil },
	}
	return NewUpkeepEpics(UpkeepConfig{
		Contracts: contracts, Epics: st, Steering: fixedSteering{}, Records: st,
	})
}

// upkeepDriverContract returns a valid contract of repo with no release steps, which an upkeep contract may not name.
// It has no id and no repository, which Check and Start set.
func upkeepDriverContract(repo string) *v1.EpicContract {
	contract := fullEpicRequest(repo, epicServiceID).GetContract()
	contract.Id = ""
	contract.Repository = ""
	contract.ReleaseSteps = nil
	return contract
}

// upkeepDriverFailures records two failure items of repo under epicServiceID, and returns their ids in ledger order.
// It fails the test on error.
func upkeepDriverFailures(t *testing.T, st *store.Store, repo string) []int64 {
	t.Helper()
	at := time.Unix(contractEpicAt, 0)
	for _, name := range []string{"TestFlakyOne", "TestFlakyTwo"} {
		rec := store.FailureRecord{
			Epic: epicServiceID, Source: "source-" + name, Commit: contractTestMainCommit,
			Ruling: store.FailureRulingUpkeep, KeyLines: "--- FAIL: " + name,
			Identity: store.FailureIdentity{
				Package: "example.com/synthetic/pkg", Test: name, Kind: store.FailureKindHang,
				Description: "timed out under load",
			},
		}
		if err := st.RecordFailure(t.Context(), rec, at); err != nil {
			t.Fatalf("RecordFailure %s: %v", name, err)
		}
	}
	items, err := st.FailureItems(t.Context(), repo)
	if err != nil {
		t.Fatalf("FailureItems: %v", err)
	}
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	if len(ids) != 2 {
		t.Fatalf("ledger has %d items, want 2", len(ids))
	}
	return ids
}

// TestUpkeepDriverStartsEpicEngine_CheckRunsProposeChecks checks that Check gives a contract that passes no line, that
// sets the contract's id and repository before it checks, gives the propose refusal of a contract missing a required
// field, and gives the release line for a contract that names release steps of its own.
func TestUpkeepDriverStartsEpicEngine_CheckRunsProposeChecks(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	repo := stepGitTestRepo(t)
	upkeepDriverSeedEpic(t, st, repo)
	upkeep := upkeepDriverEpics(t, st, repo)

	if lines := upkeep.Check(t.Context(), repo, upkeepDriverContract(repo)); len(lines) != 0 {
		t.Errorf("Check of a valid contract = %q, want no lines", lines)
	}

	missing := upkeepDriverContract(repo)
	missing.Intent = ""
	want := []string{"intent: " + epicReasonEmpty}
	if got := upkeep.Check(t.Context(), repo, missing); !slices.Equal(got, want) {
		t.Errorf("Check of a contract missing its intent = %q, want %q", got, want)
	}

	released := fullEpicRequest(repo, epicServiceID).GetContract()
	released.Id, released.Repository = "", ""
	if got, want := upkeep.Check(t.Context(), repo, released), []string{upkeepReleaseLine}; !slices.Equal(got, want) {
		t.Errorf("Check of a contract with release steps = %q, want %q", got, want)
	}
}

// TestUpkeepDriverStartsEpicEngine_StartAcceptsWithAuthorization checks that Start proposes the contract with no
// session as writer, accepts it at origin's head with the upkeep authorization as its maker, quoting the words,
// creates the epic with the built-in workflow and a steerer, and records the epic against its items, which are fixing
// and make the repository's upkeep slot held by the epic.
func TestUpkeepDriverStartsEpicEngine_StartAcceptsWithAuthorization(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	repo := stepGitTestRepo(t)
	base := epicTestBase(repo)
	upkeepDriverSeedEpic(t, st, repo)
	items := upkeepDriverFailures(t, st, repo)
	upkeep := upkeepDriverEpics(t, st, repo)

	const want = "synthetic-repo-0a1b2c3/upkeep-1"
	epic, err := upkeep.Start(t.Context(), UpkeepStart{
		Repository: repo, Authorization: upkeepDriverAuthorization, Words: upkeepDriverWords,
		Contract: upkeepDriverContract(repo), Items: items,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if epic != want {
		t.Fatalf("Start made epic %q, want %q", epic, want)
	}

	record, err := st.Contract(t.Context(), want)
	if err != nil {
		t.Fatalf("Contract %s: %v", want, err)
	}
	if record.State != store.ContractAccepted {
		t.Errorf("contract state = %s, want accepted", record.State)
	}
	if len(record.Versions) != 1 || record.Versions[0].Writer != "" {
		t.Errorf("versions = %v, want one version with no session as writer", record.Versions)
	}
	if len(record.States) != 2 {
		t.Fatalf("states = %v, want proposed then accepted", record.States)
	}
	accepted := record.States[1]
	if accepted.Base != base {
		t.Errorf("accepted base = %s, want origin's head %s", accepted.Base, base)
	}
	wantMaker := store.StageMaker{Kind: store.StageMakerUpkeep, Quote: upkeepDriverWords}
	if accepted.Maker != wantMaker {
		t.Errorf("accepted maker = %+v, want %+v", accepted.Maker, wantMaker)
	}

	row, err := st.Epic(t.Context(), want)
	if err != nil {
		t.Fatalf("Epic %s: %v", want, err)
	}
	if row.Workflow.Name != defaultWorkflowName {
		t.Errorf("workflow = %q, want the built-in %q", row.Workflow.Name, defaultWorkflowName)
	}
	if row.Steerer != fixedSteerID {
		t.Errorf("steerer = %q, want the started steering session %q", row.Steerer, fixedSteerID)
	}

	held, by, err := st.UpkeepSlot(t.Context(), repo)
	if err != nil {
		t.Fatalf("UpkeepSlot: %v", err)
	}
	if !held || by != want {
		t.Errorf("upkeep slot held = %t by %q, want held by the upkeep epic %q", held, by, want)
	}
	ledger, err := st.FailureItems(t.Context(), repo)
	if err != nil {
		t.Fatalf("FailureItems: %v", err)
	}
	for _, item := range ledger {
		if item.State != store.FailureFixing {
			t.Errorf("failure item %d is %s, want fixing", item.ID, item.State)
		}
	}
}

// TestUpkeepDriverStartsEpicEngine_RPCRefusesUpkeepMaker checks that an accept whose maker is the upkeep authorization
// is refused as permission denied from a session and from no session, and that it stores nothing.
func TestUpkeepDriverStartsEpicEngine_RPCRefusesUpkeepMaker(t *testing.T) {
	t.Parallel()
	const message = "maker: upkeep_authorization is the engine's upkeep path's call, which no RPC makes"
	upkeepMaker := &v1.StageMaker{Kind: store.StageMakerUpkeep, Quote: upkeepDriverWords}
	checkContractStateRefusals(t, []contractStateRefusal{
		{
			name: "from no session",
			seed: proposeUndecided,
			call: func(t *testing.T, server contractTestServer) error {
				t.Helper()
				return acceptWithMaker(t.Context(), server.contracts, ownerCaller, upkeepMaker)
			},
			code:    connect.CodePermissionDenied,
			message: message,
		},
		{
			name: "from a session",
			seed: proposeUndecided,
			call: func(t *testing.T, server contractTestServer) error {
				t.Helper()
				return acceptWithMaker(t.Context(), server.contracts, headlessCaller, upkeepMaker)
			},
			code:    connect.CodePermissionDenied,
			message: message,
		},
	})
}

// TestUpkeepDriverStartsEpicEngine_NameTakesTheLowestFreeNumber checks that Name takes the prefix of the repository's
// epic, not that of an epic of another repository, and the lowest number that neither a contract nor an epic holds.
func TestUpkeepDriverStartsEpicEngine_NameTakesTheLowestFreeNumber(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	repo := stepGitTestRepo(t)
	upkeepDriverSeedEpic(t, st, repo)
	upkeepDriverEpic(t, st, repo, "synthetic-repo-0a1b2c3/upkeep-1")
	upkeepDriverEpic(t, st, "/work/other-repo", "other-repo-7f6e5d4/upkeep-2")
	// upkeep-1 is held by an epic and upkeep-3 by a contract, so upkeep-2 is the lowest free number.
	held := upkeepDriverContract(repo)
	held.Id, held.Repository = "synthetic-repo-0a1b2c3/upkeep-3", repo
	storeProposedContract(t, st, held)
	upkeep := upkeepDriverEpics(t, st, repo)

	got, err := upkeep.Name(t.Context(), repo)
	if err != nil {
		t.Fatalf("Name: %v", err)
	}
	if want := "synthetic-repo-0a1b2c3/upkeep-2"; got != want {
		t.Errorf("Name = %q, want %q", got, want)
	}
}
