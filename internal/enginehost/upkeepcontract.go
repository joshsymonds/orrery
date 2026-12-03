package enginehost

import (
	"context"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/store"
)

// upkeepReleaseLine is the line Check gives a contract that names release steps of its own. The upkeep authorization
// covers release only by the repository's .orrery/project.toml steps, so an upkeep contract names none.
const upkeepReleaseLine = "release_steps: the upkeep authorization covers release only by the repository's " +
	".orrery/project.toml steps, so the contract names none"

// UpkeepEpicRecorder records the upkeep epics a start makes. *store.Store satisfies it.
type UpkeepEpicRecorder interface {
	RecordUpkeepEpic(
		ctx context.Context, epic, repository string, authorization int64, items []int64, at time.Time,
	) error
}

// UpkeepConfig is what NewUpkeepEpics makes upkeep epics with. Contracts, Epics, Steering, Hosts, Host, Placement and
// Roots are the configuration the Contracts and Epics services are served with, so an upkeep contract is checked and
// accepted, and its epic created, as an owner's would be. Records is the store each upkeep epic is recorded in.
type UpkeepConfig struct {
	Contracts *Contracts
	Epics     EpicCommands
	Steering  SteeringSessions
	Hosts     hostexec.Hosts
	Host      string
	Placement HostPlacer
	Roots     map[string]hostrepo.RootLister
	Records   UpkeepEpicRecorder
}

// UpkeepEpics makes the upkeep epics of a repository in process, under the owner's upkeep authorization: it names a
// free contract id, checks the contract a drafting pass wrote, proposes and accepts it with the authorization as its
// maker, creates its epic, and records the epic against the failure items it fixes. It uses the same checks and store
// writes the Contracts and Epics RPCs use, and a contract it proposes has no session as writer.
type UpkeepEpics struct {
	contracts *contractService
	epics     *epicService
	records   UpkeepEpicRecorder
}

// NewUpkeepEpics returns the UpkeepEpics that cfg configures.
func NewUpkeepEpics(cfg UpkeepConfig) *UpkeepEpics {
	return &UpkeepEpics{
		contracts: &contractService{contracts: cfg.Contracts},
		epics: &epicService{
			epics: cfg.Epics, steering: cfg.Steering, hosts: cfg.Hosts, host: cfg.Host, placement: cfg.Placement,
			roots: cfg.Roots,
		},
		records: cfg.Records,
	}
}

// UpkeepStart is what UpkeepEpics.Start makes an upkeep epic of: the repository it is for, the upkeep authorization
// it is made under, the authorization's Words, the contract it is made of, and the failure items it is made to fix.
// Words are the owner's words the authorization was granted with, which the accept quotes.
type UpkeepStart struct {
	Repository    string
	Authorization int64
	Words         string
	Contract      *v1.EpicContract
	Items         []int64
}

// Base returns origin's default branch head in repository, the commit an upkeep contract is accepted at. It is the
// commit the Contracts' OriginHead returns, as AcceptContract reads it.
func (u *UpkeepEpics) Base(ctx context.Context, repository string) (string, error) {
	return u.contracts.originHead(ctx, repository)
}

// Name returns a free contract id for an upkeep contract of repository: the prefix of the repository's newest epic,
// followed by /upkeep-<n>, with n the lowest number that no contract or epic holds. The prefix is the part of the
// epic's id before its slash, so the id has the form an epic id has. It refuses, with an error, a repository that has
// no epic to take the prefix from.
func (u *UpkeepEpics) Name(ctx context.Context, repository string) (string, error) {
	epics, err := u.epics.epics.EpicListings(ctx)
	if err != nil {
		return "", fmt.Errorf("list epics: %w", err)
	}
	contracts, err := u.contracts.contracts.Store.Contracts(ctx)
	if err != nil {
		return "", fmt.Errorf("list contracts: %w", err)
	}
	held := make(map[string]bool, len(epics)+len(contracts))
	var prefix string
	var newest time.Time
	found := false
	for _, epic := range epics {
		held[epic.ID] = true
		if epic.Repository != repository {
			continue
		}
		if !found || epic.Created.After(newest) {
			prefix, _, _ = strings.Cut(epic.ID, "/")
			newest = epic.Created
			found = true
		}
	}
	if !found {
		return "", fmt.Errorf("repository %s: no epic to take the id prefix of an upkeep contract from", repository)
	}
	for _, contract := range contracts {
		held[contract.ID] = true
	}
	for n := 1; ; n++ {
		id := fmt.Sprintf("%s/upkeep-%d", prefix, n)
		if !held[id] {
			return id, nil
		}
	}
}

// Check returns the lines that refuse contract as an upkeep contract of repository, and none when it passes. It sets
// the contract's id to the one Name returns and its repository to repository, then runs the checks propose runs: the
// id, the body, the Quality Bar and the decisions. It adds one line when the contract names release steps of its own.
func (u *UpkeepEpics) Check(ctx context.Context, repository string, contract *v1.EpicContract) []string {
	id, err := u.Name(ctx, repository)
	if err != nil {
		return []string{err.Error()}
	}
	return u.refusals(ctx, id, repository, contract)
}

// refusals sets contract's id to id and its repository to repository, and returns the lines that refuse it: the refusal
// of the checks a contract's propose runs, then the release line when the contract names release steps.
func (u *UpkeepEpics) refusals(ctx context.Context, id, repository string, contract *v1.EpicContract) []string {
	contract.Id = id
	contract.Repository = repository
	var lines []string
	if err := u.contracts.checkContract(ctx, id, contract, nil); err != nil {
		lines = append(lines, refusalText(err))
	}
	if len(contract.GetReleaseSteps()) > 0 {
		lines = append(lines, upkeepReleaseLine)
	}
	return lines
}

// Start proposes start's contract as version 1 with no session as writer, accepts it at origin's default branch head
// with the upkeep authorization as its maker, quoting start's words, creates its epic as CreateEpic does, with the
// built-in workflow and no conversation, and records the epic against start's items. It returns the epic's id. A
// failure at any step returns an error that names the step: the check, the propose, the accept, the create or the
// record. A failure after a step has stored something leaves that step stored.
func (u *UpkeepEpics) Start(ctx context.Context, start UpkeepStart) (string, error) {
	id, err := u.Name(ctx, start.Repository)
	if err != nil {
		return "", fmt.Errorf("name: %w", err)
	}
	if lines := u.refusals(ctx, id, start.Repository, start.Contract); len(lines) > 0 {
		return "", fmt.Errorf("check %s: %s", id, strings.Join(lines, "; "))
	}
	if err = u.propose(ctx, id, start); err != nil {
		return "", fmt.Errorf("propose %s: %w", id, err)
	}
	if err = u.accept(ctx, id, start); err != nil {
		return "", fmt.Errorf("accept %s: %w", id, err)
	}
	// The epic takes the contract's id, so the id is the epic's.
	if _, err = u.epics.CreateEpic(ctx, connect.NewRequest(&v1.CreateEpicRequest{Id: id})); err != nil {
		return "", fmt.Errorf("create %s: %w", id, err)
	}
	if err = u.records.RecordUpkeepEpic(
		ctx, id, start.Repository, start.Authorization, start.Items, u.contracts.contracts.Now(),
	); err != nil {
		return "", fmt.Errorf("record %s: %w", id, err)
	}
	return id, nil
}

// propose stores start's contract under id as version 1 in state proposed, with no session as its writer. Its words
// name the upkeep authorization. A settings file that does not read refuses it, as ProposeContract does.
func (u *UpkeepEpics) propose(ctx context.Context, id string, start UpkeepStart) error {
	svc := u.contracts
	words := fmt.Sprintf("Upkeep epic under upkeep authorization %d over %s.", start.Authorization, start.Repository)
	if _, err := svc.contractLengthWarnings(start.Contract, nil); err != nil {
		return err
	}
	version, err := contractVersionOf(id, start.Contract, nil, words, "", svc.contracts.Now().Unix())
	if err != nil {
		return err
	}
	err = svc.storeProposal(ctx, id, "", version)
	if err != nil {
		return err
	}
	return svc.logContract(ctx, id, "proposed", "", words)
}

// accept accepts the contract under id at origin's default branch head, with the upkeep authorization as its maker,
// quoting start's words. It asks the Contracts' AcceptCheck of the contract first, as AcceptContract does.
func (u *UpkeepEpics) accept(ctx context.Context, id string, start UpkeepStart) error {
	svc := u.contracts
	open, err := svc.acceptOpenOf(ctx, id, nil)
	if err != nil {
		return err
	}
	base, err := svc.originHead(ctx, start.Repository)
	if err != nil {
		return fmt.Errorf("base: fetch origin's default branch: %w", err)
	}
	change := svc.contractChange("", start.Words)
	change.Base = base
	change.Maker = store.StageMaker{Kind: store.StageMakerUpkeep, Quote: start.Words}
	change.Open = open
	if err = svc.contracts.Store.AcceptContract(ctx, id, change); err != nil {
		return acceptRefusal(id, err)
	}
	return svc.logContract(ctx, id, "accepted", "", start.Words)
}
