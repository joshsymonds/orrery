package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The states a failure item is in: FailureOpen, FailureFixing, FailureClosed and FailureSetAside.
const (
	FailureOpen     = "open"
	FailureFixing   = "fixing"
	FailureClosed   = "closed"
	FailureSetAside = "set_aside"
)

// The rulings a failure occurrence records. The triage's verdicts environment and flake, kinds.TriageEnvironment and
// kinds.TriageFlake, are rulings an occurrence may record too.
const (
	FailureRulingBase   = "base"
	FailureRulingUpkeep = "upkeep"
)

// ErrFailureItemNotFound is returned when no failure item has the id asked for.
var ErrFailureItemNotFound = errors.New("failure item not found")

// ErrFailureDelegationNotFound is returned when a failure's design and delegation are not a pair design_delegations
// holds.
var ErrFailureDelegationNotFound = errors.New("failure delegation not found")

// ErrFailureRecordUnnamed is returned when a failure record names neither an epic nor a repository.
var ErrFailureRecordUnnamed = errors.New("failure record names neither an epic nor a repository")

// The kinds a failure is sorted into. FailureKinds lists them in this order.
const (
	FailureKindAssertion   = "assertion"
	FailureKindHang        = "hang"
	FailureKindPanic       = "panic"
	FailureKindBuild       = "build"
	FailureKindLint        = "lint"
	FailureKindCleanup     = "cleanup"
	FailureKindEnvironment = "environment"
	FailureKindCost        = "cost"
	FailureKindClock       = "clock"
	FailureKindOther       = "other"
)

// FailureKinds returns the kinds a failure is sorted into, the FailureKind constants in order.
func FailureKinds() []string {
	return []string{
		FailureKindAssertion, FailureKindHang, FailureKindPanic, FailureKindBuild, FailureKindLint,
		FailureKindCleanup, FailureKindEnvironment, FailureKindCost, FailureKindClock, FailureKindOther,
	}
}

// FailureIdentity is what a failure is keyed by in the ledger: its package, test, file, sign and kind, with the
// description the failure gave.
type FailureIdentity struct {
	// Package is the package the failure is in.
	Package string
	// Test is the test the failure is in; empty when it is in none.
	Test string
	// File is the file the failure names; empty when it names none.
	File string
	// Sign is the sign the failure is keyed by, as the gate reports it.
	Sign string
	// Kind is the kind of the failure, one of FailureKinds.
	Kind string
	// Description is what the failure said.
	Description string
}

// FailureRecord is one occurrence of a failure an epic's gate reported and the epic did not cause, or an upkeep finding
// a step reported with no epic: the epic whose gate reported it or else the repository it is recorded under, the source
// it was reported from, the commit it ran on, the ruling, the key lines that name it and the identity it is keyed by.
type FailureRecord struct {
	// Epic is the epic whose gate reported the failure; its repository is the one the failure is recorded under. Empty
	// for a record that names no epic, which Repository places.
	Epic string
	// Repository is the repository the failure is recorded under when Epic is empty, as a read-only step with no epic
	// records its upkeep under the repository its detached worktree is cut from. It is ignored when Epic is set.
	Repository string
	// Module is the Go module path of the repository the recorder ran in, read from the module line of go.mod at that
	// repository's root, and empty when there is no readable go.mod. It keys the package of the failure: a package
	// under it is keyed by its directory relative to the module root (see failurePackage).
	Module string
	// Task is the label of the epic's task whose step reported the failure, empty when none did. A record with an epic
	// and a task may wake the epic's planner (see knownFailureTrigger).
	Task string
	// Source is where the failure was reported from; a source reports an item once.
	Source string
	// Commit is the commit the gate ran on.
	Commit string
	// Ruling is what the triage ruled the failure, FailureRulingBase or FailureRulingUpkeep, or a triage verdict.
	Ruling string
	// KeyLines are the lines that name the failure in the gate's output.
	KeyLines string
	// Item, when not zero, is the id of the open ledger item of the epic's repository the occurrence joins. Otherwise
	// RecordFailure finds or makes the item from Identity, so a caller leaves Item zero.
	Item int64
	// Identity is what the failure is keyed by.
	Identity FailureIdentity
}

// FailureOccurrence is one report of a ledger item: the epic and source it was reported from, the commit, the ruling,
// the key lines, what it said and when it was reported.
type FailureOccurrence struct {
	// ID is the occurrence's id.
	ID int64
	// Item is the id of the ledger item the occurrence belongs to.
	Item int64
	// Epic is the epic whose gate reported the failure; empty when a step with no epic reported it.
	Epic string
	// Source is where the failure was reported from.
	Source string
	// Commit is the commit the gate ran on.
	Commit string
	// Ruling is what the triage ruled the failure.
	Ruling string
	// KeyLines are the lines that name the failure in the gate's output.
	KeyLines string
	// Description is what the failure said in this report.
	Description string
	// Created is when the failure was reported.
	Created time.Time
}

// FailureMaker is who moved a ledger item to its state, and why. Delegation is the seq of the design delegation the
// maker rests on in design_delegations, zero for none, and DelegationWords is that delegation's message, filled on
// reads.
type FailureMaker struct {
	// Kind is the kind of maker: owner_serve, owner_conversation or conversation.
	Kind string
	// Quote is the owner's words, for owner_conversation.
	Quote string
	// Reason is the reason the maker gave, for conversation.
	Reason string
	// Session is the session the maker ran in.
	Session string
	// Design is the design whose delegation a conversation rests on.
	Design string
	// Delegation is the seq of that delegation in design_delegations; zero for none.
	Delegation int64
	// DelegationWords is the delegation's message, filled on reads.
	DelegationWords string
}

// FailureStateChange is a move of a ledger item to a state: the state, the words it is made with, the epic fixing the
// item for FailureFixing, and who made the move.
type FailureStateChange struct {
	// State is one of FailureOpen, FailureFixing, FailureClosed and FailureSetAside.
	State string
	// Words are the words the state change is made with.
	Words string
	// Epic is the epic fixing the item, for FailureFixing.
	Epic string
	// Maker is who made the state change.
	Maker FailureMaker
}

// FailureItem is one ledger item: a failure a repository's gates reported and the epics did not cause, with its state,
// the words its last state change was made with, how many occurrences it has and its newest occurrence.
type FailureItem struct {
	// ID is the item's id.
	ID int64
	// Repository is the repository the failure is recorded under.
	Repository string
	// Identity is what the item is keyed by.
	Identity FailureIdentity
	// State is one of FailureOpen, FailureFixing, FailureClosed and FailureSetAside.
	State string
	// Words are the words the item's last state change was made with.
	Words string
	// FixingEpic is the epic that last fixed the item, kept through later state changes; empty when none did.
	FixingEpic string
	// Maker is who moved the item to its state, and why.
	Maker FailureMaker
	// Occurrences is how many occurrences the item has.
	Occurrences int
	// Newest is the item's newest occurrence; zero when it has none.
	Newest FailureOccurrence
	// Created is when the item was first recorded.
	Created time.Time
	// Changed is when the item last changed.
	Changed time.Time
}

// ErrFailureStateUnknown is returned when an item is asked to move to a state that is not one of the four failure
// states.
var ErrFailureStateUnknown = errors.New("unknown failure state")

// ErrFailureEpicState is returned when a state change names a fixing epic its state does not take: a fixing change that
// names no epic, or a change to another state that names one.
var ErrFailureEpicState = errors.New("failure epic does not match its state")

// validFailureState reports whether state is one of the four states a failure item may be in.
func validFailureState(state string) bool {
	switch state {
	case FailureOpen, FailureFixing, FailureClosed, FailureSetAside:
		return true
	default:
		return false
	}
}

// LedgerRepository returns the repository epic's failures are recorded under: the repository of the newest version of
// the contract whose id is epic's id, or epic's own repository when the epic has no contract. It returns an error that
// matches
// ErrNoEpic when no epic has that id.
func (s *Store) LedgerRepository(ctx context.Context, epic string) (string, error) {
	return ledgerRepository(ctx, sqlcgen.New(s.read), epic)
}

// ledgerRepository returns the repository epic's failures are recorded under, as queries reads it. See
// LedgerRepository.
func ledgerRepository(ctx context.Context, queries *sqlcgen.Queries, epic string) (string, error) {
	repository, err := queries.GetNewestContractRepository(ctx, epic)
	if err == nil {
		return repository, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read the contract of epic %s: %w", epic, err)
	}
	repository, err = queries.GetEpicRepository(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("epic %s: %w", epic, ErrNoEpic)
	}
	if err != nil {
		return "", fmt.Errorf("read the repository of epic %s: %w", epic, err)
	}
	return repository, nil
}

// RecordFailure records one occurrence of a failure at time at under the repository of rec's epic, or under
// rec.Repository when rec names no epic, in one store write. The occurrence joins the item rec.Item names when that
// item is of the repository and open. Otherwise it joins the item of the repository keyed by rec.Identity's package,
// test, file, sign and kind, in any state: a closed item is reopened, and a set aside or fixing item gains the
// occurrence and keeps its state. The package is keyed as failurePackage gives it under rec.Module, and an occurrence
// whose key finds no item joins the item stored under the import path form of its package, if there is one. Otherwise
// the item is created open with rec.Identity. The item keeps rec.Identity's description, stored on each occurrence and
// never compared. A repeat of rec.Source for the item writes nothing. A new occurrence of an open item by a task that an
// earlier occurrence of the item for the epic did not come from also adds the epic's planner trigger (see
// knownFailureTrigger). It returns an error that matches ErrNoEpic when no epic has rec.Epic, and one that matches
// ErrFailureRecordUnnamed when rec names neither an epic nor a repository.
func (s *Store) RecordFailure(ctx context.Context, rec FailureRecord, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		repository, err := recordRepository(ctx, queries, rec)
		if err != nil {
			return err
		}
		item, err := failureItemToJoin(ctx, queries, repository, rec, at)
		if err != nil {
			return err
		}
		joined, err := queries.InsertFailureOccurrenceOnce(ctx, sqlcgen.InsertFailureOccurrenceOnceParams{
			Item: item.ID, Epic: rec.Epic, Source: rec.Source, CommitID: rec.Commit, Ruling: rec.Ruling,
			KeyLines: rec.KeyLines, Description: rec.Identity.Description, Created: at.Unix(),
		})
		if err != nil {
			return fmt.Errorf("record an occurrence of failure item %d: %w", item.ID, err)
		}
		if joined == 0 {
			return nil
		}
		err = knownFailureTrigger(ctx, queries, rec, item, at)
		if err != nil {
			return err
		}
		state, words := item.State, item.Words
		if state == FailureClosed {
			state, words = FailureOpen, ""
		}
		if err = queries.JoinFailureItem(ctx, sqlcgen.JoinFailureItemParams{
			State: state, Words: words, Description: rec.Identity.Description, Changed: at.Unix(), ID: item.ID,
		}); err != nil {
			return fmt.Errorf("join failure item %d: %w", item.ID, err)
		}
		return nil
	})
}

// knownFailureTrigger adds the pending trigger that wakes rec's epic's planner, in the write that records rec's
// occurrence of item. It adds one when rec has an epic and a task, item was open before the write, and an earlier
// occurrence of item for the epic came from a different task whose step has a task label. The trigger's id is
// known:<item>:<task>, so each item wakes the planner once per task that newly reports it, and its cause names the
// item, the reporting task, the earlier task and the earlier report's description. item is the item as it was before
// the occurrence was written. An occurrence whose source is rec's own, which the write just stored, is not earlier.
func knownFailureTrigger(
	ctx context.Context, queries *sqlcgen.Queries, rec FailureRecord, item sqlcgen.FailureItem, at time.Time,
) error {
	if rec.Epic == "" || rec.Task == "" || item.State != FailureOpen {
		return nil
	}
	occurrences, err := queries.ListFailureOccurrences(ctx, item.ID)
	if err != nil {
		return fmt.Errorf("list occurrences of failure item %d: %w", item.ID, err)
	}
	for _, occurrence := range occurrences {
		if occurrence.Epic != rec.Epic || occurrence.Source == rec.Source {
			continue
		}
		var step sqlcgen.Step
		step, err = queries.GetStep(ctx, occurrence.Source)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read step %s of failure item %d: %w", occurrence.Source, item.ID, err)
		}
		if step.Task == "" || step.Task == rec.Task {
			continue
		}
		cause := fmt.Sprintf("%s reported open ledger item %d (%s %s) that %s reported: %s",
			rec.Task, item.ID, item.Package, item.Test, step.Task, occurrence.Description)
		return insertTriggerOnce(ctx, queries, rec.Epic, fmt.Sprintf("known:%d:%s", item.ID, rec.Task), cause, at)
	}
	return nil
}

// recordRepository returns the repository rec is recorded under, as queries reads it: the repository of rec's epic, as
// ledgerRepository gives it, when rec names an epic, and rec.Repository otherwise. It returns an error that matches
// ErrFailureRecordUnnamed when rec names neither.
func recordRepository(ctx context.Context, queries *sqlcgen.Queries, rec FailureRecord) (string, error) {
	if rec.Epic != "" {
		return ledgerRepository(ctx, queries, rec.Epic)
	}
	if rec.Repository == "" {
		return "", ErrFailureRecordUnnamed
	}
	return rec.Repository, nil
}

// failureItemToJoin returns the ledger item of repository that rec's occurrence joins, as queries reads and writes it.
// It is the open item rec.Item names when that item is of repository, and otherwise the item keyed by rec.Identity,
// which is
// created open when no item has that key. The item is returned as it was before the occurrence.
func failureItemToJoin(
	ctx context.Context, queries *sqlcgen.Queries, repository string, rec FailureRecord, at time.Time,
) (sqlcgen.FailureItem, error) {
	if rec.Item != 0 {
		named, err := queries.GetFailureItem(ctx, rec.Item)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return sqlcgen.FailureItem{}, fmt.Errorf("read failure item %d: %w", rec.Item, err)
		}
		if err == nil && named.Repository == repository && named.State == FailureOpen {
			return named, nil
		}
	}
	pkg, importPath := failurePackage(rec.Identity.Package, rec.Module)
	key := sqlcgen.GetFailureItemIDParams{
		Repository: repository, Package: pkg, Test: rec.Identity.Test, File: rec.Identity.File,
		Sign: rec.Identity.Sign, Kind: rec.Identity.Kind,
	}
	id, err := findFailureItemID(ctx, queries, key, importPath)
	if errors.Is(err, sql.ErrNoRows) {
		if err = queries.InsertFailureItemOnce(ctx, sqlcgen.InsertFailureItemOnceParams{
			Repository:  repository,
			Package:     key.Package,
			Test:        key.Test,
			File:        key.File,
			Sign:        key.Sign,
			Kind:        key.Kind,
			Description: rec.Identity.Description,
			State:       FailureOpen,
			Created:     at.Unix(),
			Changed:     at.Unix(),
		}); err != nil {
			return sqlcgen.FailureItem{}, fmt.Errorf("create failure item of %s: %w", key.Test, err)
		}
		id, err = queries.GetFailureItemID(ctx, key)
	}
	if err != nil {
		return sqlcgen.FailureItem{}, fmt.Errorf("find failure item of %s: %w", key.Test, err)
	}
	item, err := queries.GetFailureItem(ctx, id)
	if err != nil {
		return sqlcgen.FailureItem{}, fmt.Errorf("read failure item %d: %w", id, err)
	}
	return item, nil
}

// failurePackage returns the package an item keyed by pkg under module is stored under. An empty pkg names no package
// and is kept empty. Otherwise pkg has a leading "./" and a trailing "/" trimmed, and the root is ".". When module is
// set and pkg is module or under module + "/", the key is its directory relative to the module root, "." for the root;
// any other package is kept as trimmed. It also returns the import path form of the same package, module + "/" +
// directory, which an item recorded before packages were keyed by directory is stored under, or "" when module is empty
// or pkg names none.
func failurePackage(pkg, module string) (key, importPath string) {
	if pkg == "" {
		return "", ""
	}
	dir := strings.TrimSuffix(strings.TrimPrefix(pkg, "./"), "/")
	if dir == "" {
		dir = "."
	}
	if module == "" {
		return dir, ""
	}
	switch {
	case dir == module:
		dir = "."
	case strings.HasPrefix(dir, module+"/"):
		dir = strings.TrimPrefix(dir, module+"/")
	}
	importPath = module
	if dir != "." {
		importPath = module + "/" + dir
	}
	return dir, importPath
}

// findFailureItemID returns the id of the item keyed by key. When no item has that key and importPath is set, it
// returns the id of the item keyed by importPath in key's place, which an item recorded under the import path form of
// the package is stored under. It returns an error that matches sql.ErrNoRows when neither item exists.
func findFailureItemID(
	ctx context.Context, queries *sqlcgen.Queries, key sqlcgen.GetFailureItemIDParams, importPath string,
) (int64, error) {
	id, err := queries.GetFailureItemID(ctx, key)
	if errors.Is(err, sql.ErrNoRows) && importPath != "" {
		key.Package = importPath
		id, err = queries.GetFailureItemID(ctx, key)
	}
	if err != nil {
		return 0, fmt.Errorf("read the id of failure item of %s: %w", key.Test, err)
	}
	return id, nil
}

// FailureFilter names the ledger items FailureItems lists: those of Repository, or of every repository when it is
// empty; only those in state FailureOpen when Open is set; and, when Search is not empty, only those whose package,
// test, file, sign, kind or description holds it, compared without case.
type FailureFilter struct {
	Repository string
	Open       bool
	Search     string
}

// FailureItems returns the items filter names, most recently changed first, each with its occurrence count and newest
// occurrence.
func (s *Store) FailureItems(ctx context.Context, filter FailureFilter) ([]FailureItem, error) {
	state := ""
	if filter.Open {
		state = FailureOpen
	}
	var items []FailureItem
	err := s.readFailureLedger(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.ListFailureItems(ctx, sqlcgen.ListFailureItemsParams{
			Repository: filter.Repository, State: state,
		})
		if err != nil {
			return fmt.Errorf("list failure items of %s: %w", filter.Repository, err)
		}
		if filter.Search != "" {
			rows = slices.DeleteFunc(rows, func(row sqlcgen.FailureItem) bool {
				return !failureHolds(row, filter.Search)
			})
		}
		items, err = failureItemsOf(ctx, queries, rows)
		return err
	})
	return items, err
}

// failureHolds reports whether row's package, test, file, sign, kind or description holds search, compared without
// case.
func failureHolds(row sqlcgen.FailureItem, search string) bool {
	search = strings.ToLower(search)
	for _, field := range []string{row.Package, row.Test, row.File, row.Sign, row.Kind, row.Description} {
		if strings.Contains(strings.ToLower(field), search) {
			return true
		}
	}
	return false
}

// The reasons an open ledger item is listed whole in a step's prompt. A planner turn and an implementer are shown the
// items their epic reported (KnownFailureReported) and those whose package is one of the directories they work in
// (KnownFailureDirectory), as KnownFailures chooses them. A gate's triage is shown the items its epic reported, those
// whose package or test the failed gate's output names (KnownFailureOutput) and those whose sign is the failure's sign
// (KnownFailureSign), as RelatedFailures chooses them.
const (
	KnownFailureReported  = "reported"
	KnownFailureDirectory = "directory"
	KnownFailureOutput    = "output"
	KnownFailureSign      = "sign"
)

// KnownFailureQuery names the known failures an epic's turn or task is shown. Epic is the epic, and Dirs the
// repository-relative directories the turn or task works in.
type KnownFailureQuery struct {
	Epic string
	Dirs []string
}

// KnownFailure is an open ledger item a selection chose, and Why, the reason it was chosen: one of the KnownFailure
// reasons.
type KnownFailure struct {
	FailureItem
	Why string
}

// LedgerSlice is the part of the failure ledger a step's prompt lists whole: Repository, the repository whose ledger it
// is cut from; Items, the open items chosen for the step, each once under the first reason that chose it; and Others,
// the number of the repository's other open items, which the prompt counts and names the commands that read
// (OthersLine).
type LedgerSlice struct {
	Repository string
	Items      []KnownFailure
	Others     int
}

// OthersLine returns the line a ledger section ends with: how many open items of the repository it leaves out, and the
// commands of the orrery CLI that search them and read one whole, or that no other item is open.
func (s LedgerSlice) OthersLine() string {
	if s.Others == 0 {
		return "No other item of the failure ledger of " + s.Repository + " is open."
	}
	count := fmt.Sprintf("%d other open items of the failure ledger of %s are not listed here.", s.Others, s.Repository)
	if s.Others == 1 {
		count = "1 other open item of the failure ledger of " + s.Repository + " is not listed here."
	}
	return count + " To search them, `orrery failures --repository " + shellWord(s.Repository) +
		" --open --search <word>` prints each open item whose package, test, file, sign, kind or description holds the " +
		"word, with its description, and `orrery failures show <item>` prints one item whole, with its occurrences."
}

// shellPlain is the characters a word of a shell line may hold unquoted: letters, digits and the characters a path
// needs.
const shellPlain = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-+:@,="

// shellWord returns word as one word of a shell line: as it is when it holds only shellPlain characters, and
// single-quoted otherwise.
func shellWord(word string) string {
	if word != "" && strings.Trim(word, shellPlain) == "" {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// KnownFailures returns the slice of the ledger a query chooses: the open items an occurrence of q.Epic reported, items
// with no package included, then the open items whose package is one of q.Dirs, each once under its first reason,
// with the number of the other open items of the repository LedgerRepository gives for q.Epic. Within each reason the
// items are ordered by occurrence count, most first, then most recently changed. A directory is compared as the ledger
// keys packages, with a leading "./" and a trailing "/" trimmed, and a directory that is empty once trimmed names no
// package. It returns an error that matches ErrNoEpic when no epic has q.Epic.
func (s *Store) KnownFailures(ctx context.Context, q KnownFailureQuery) (LedgerSlice, error) {
	var slice LedgerSlice
	err := s.readFailureLedger(ctx, func(queries *sqlcgen.Queries) error {
		var err error
		slice, err = knownFailuresOf(ctx, queries, q)
		return err
	})
	if err != nil {
		return LedgerSlice{}, err
	}
	return slice, nil
}

// knownGroup is the open items one reason chose, in the order the reads return them.
type knownGroup struct {
	why  string
	rows []sqlcgen.FailureItem
}

// knownFailuresOf returns the slice of the ledger query chooses, as queries reads it: each item of the groups
// knownGroupsOf gives once, under the first reason that chose it, and the count of the repository's other open items.
func knownFailuresOf(ctx context.Context, queries *sqlcgen.Queries, query KnownFailureQuery) (LedgerSlice, error) {
	repository, err := ledgerRepository(ctx, queries, query.Epic)
	if err != nil {
		return LedgerSlice{}, err
	}
	groups, err := knownGroupsOf(ctx, queries, query, repository)
	if err != nil {
		return LedgerSlice{}, err
	}
	items, err := knownItemsOf(ctx, queries, groups)
	if err != nil {
		return LedgerSlice{}, err
	}
	open, err := queries.CountOpenFailureItems(ctx, repository)
	if err != nil {
		return LedgerSlice{}, fmt.Errorf("count open failure items of %s: %w", repository, err)
	}
	return LedgerSlice{Repository: repository, Items: items, Others: int(open) - len(items)}, nil
}

// knownGroupsOf returns the groups of open items query chooses in repository, in the order their reasons are tried: the
// items query.Epic reported, then the items in query.Dirs.
func knownGroupsOf(
	ctx context.Context, queries *sqlcgen.Queries, query KnownFailureQuery, repository string,
) ([]knownGroup, error) {
	reported, err := reportedGroup(ctx, queries, repository, query.Epic)
	if err != nil {
		return nil, err
	}
	groups := []knownGroup{reported}
	packages := knownPackages(query.Dirs)
	if len(packages) > 0 {
		var inDirs []sqlcgen.FailureItem
		inDirs, err = queries.ListOpenFailureItemsInPackages(ctx, sqlcgen.ListOpenFailureItemsInPackagesParams{
			Repository: repository, Packages: packages,
		})
		if err != nil {
			return nil, fmt.Errorf("list open failure items in the directories of %s: %w", query.Epic, err)
		}
		groups = append(groups, knownGroup{why: KnownFailureDirectory, rows: inDirs})
	}
	return groups, nil
}

// reportedGroup returns the group of the open items of repository an occurrence of epic reported, as queries reads
// them.
func reportedGroup(ctx context.Context, queries *sqlcgen.Queries, repository, epic string) (knownGroup, error) {
	reported, err := queries.ListEpicReportedOpenFailureItems(ctx, sqlcgen.ListEpicReportedOpenFailureItemsParams{
		Repository: repository, Epic: epic,
	})
	if err != nil {
		return knownGroup{}, fmt.Errorf("list open failure items reported by epic %s: %w", epic, err)
	}
	return knownGroup{why: KnownFailureReported, rows: reported}, nil
}

// RelatedFailureQuery names a failure of an epic's gate whose related open items a triage is shown. Epic is the epic,
// Names reports whether the failed gate's output names a text, a package or a test, as a triage's named identity is
// held to it (kinds.OutputNames), and Sign is the sign the failure is keyed by when nothing names it.
type RelatedFailureQuery struct {
	Epic  string
	Names func(text string) bool
	Sign  string
}

// RelatedFailures returns the slice of the ledger related to the failure query names, in the repository
// LedgerRepository gives for query.Epic: the open items an occurrence of query.Epic reported; then those whose package
// or test query.Names holds, a package of "." left out, since the root of a module is keyed by a name nearly every line
// holds, so only its test names such an item; then those whose sign is query.Sign, when it is not empty. Each is chosen
// once under its first reason, and within each reason the items are ordered by occurrence count, most first, then most
// recently changed. The slice counts the repository's other open items. It returns an error that matches ErrNoEpic
// when no epic has query.Epic.
func (s *Store) RelatedFailures(ctx context.Context, query RelatedFailureQuery) (LedgerSlice, error) {
	var slice LedgerSlice
	err := s.readFailureLedger(ctx, func(queries *sqlcgen.Queries) error {
		repository, err := ledgerRepository(ctx, queries, query.Epic)
		if err != nil {
			return err
		}
		reported, err := reportedGroup(ctx, queries, repository, query.Epic)
		if err != nil {
			return err
		}
		open, err := queries.ListOpenFailureItemsByOccurrences(ctx, repository)
		if err != nil {
			return fmt.Errorf("list open failure items of %s: %w", repository, err)
		}
		named, signed := relatedGroups(open, query)
		items, err := knownItemsOf(ctx, queries, []knownGroup{reported, named, signed})
		if err != nil {
			return err
		}
		slice = LedgerSlice{Repository: repository, Items: items, Others: len(open) - len(items)}
		return nil
	})
	if err != nil {
		return LedgerSlice{}, err
	}
	return slice, nil
}

// relatedGroups returns the groups of the open rows related to the failure query names, each in the order of rows:
// those whose package, other than ".", or test query.Names holds, and those whose sign is query.Sign when it is not
// empty.
func relatedGroups(rows []sqlcgen.FailureItem, query RelatedFailureQuery) (named, signed knownGroup) {
	named, signed = knownGroup{why: KnownFailureOutput}, knownGroup{why: KnownFailureSign}
	for _, row := range rows {
		byPackage := row.Package != "" && row.Package != "." && query.Names(row.Package)
		if byPackage || (row.Test != "" && query.Names(row.Test)) {
			named.rows = append(named.rows, row)
		}
		if query.Sign != "" && row.Sign == query.Sign {
			signed.rows = append(signed.rows, row)
		}
	}
	return named, signed
}

// knownItemsOf returns the items of groups as known failures, each once, under the reason of the first group that
// holds it, with its occurrence count and newest occurrence read with queries.
func knownItemsOf(ctx context.Context, queries *sqlcgen.Queries, groups []knownGroup) ([]KnownFailure, error) {
	out := []KnownFailure{}
	chosen := make(map[int64]bool)
	for _, group := range groups {
		for _, row := range group.rows {
			if chosen[row.ID] {
				continue
			}
			chosen[row.ID] = true
			item, err := failureItemWithOccurrences(ctx, queries, row)
			if err != nil {
				return nil, err
			}
			out = append(out, KnownFailure{FailureItem: item, Why: group.why})
		}
	}
	return out, nil
}

// knownPackages returns dirs as the ledger keys packages: each with a leading "./" and a trailing "/" trimmed, and
// without the directories that are empty once trimmed.
func knownPackages(dirs []string) []string {
	packages := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		if pkg := strings.TrimSuffix(strings.TrimPrefix(dir, "./"), "/"); pkg != "" {
			packages = append(packages, pkg)
		}
	}
	return packages
}

// FailureItemOccurrences returns the item with id, with its occurrence count and newest occurrence, and its
// occurrences,
// oldest first. It returns an error that matches ErrFailureItemNotFound when no item has that id.
func (s *Store) FailureItemOccurrences(ctx context.Context, id int64) (FailureItem, []FailureOccurrence, error) {
	var (
		item        FailureItem
		occurrences []FailureOccurrence
	)
	err := s.readFailureLedger(ctx, func(queries *sqlcgen.Queries) error {
		row, err := queries.GetFailureItem(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("failure item %d: %w", id, ErrFailureItemNotFound)
		}
		if err != nil {
			return fmt.Errorf("read failure item %d: %w", id, err)
		}
		if item, err = failureItemWithOccurrences(ctx, queries, row); err != nil {
			return err
		}
		rows, err := queries.ListFailureOccurrences(ctx, id)
		if err != nil {
			return fmt.Errorf("list occurrences of failure item %d: %w", id, err)
		}
		occurrences = make([]FailureOccurrence, 0, len(rows))
		for _, row := range rows {
			occurrences = append(occurrences, failureOccurrenceOf(row))
		}
		return nil
	})
	if err != nil {
		return FailureItem{}, nil, err
	}
	return item, occurrences, nil
}

// SetFailure moves the item with id to change's state, with change's words and maker, at time at, in one store write.
// A fixing change names the epic fixing the item, which is stored as fixing_epic. A change to any other state names no
// epic, and the item keeps the fixing_epic it had. The maker is stored whole, so a change with no maker stores none.
// It refuses an item no one holds with an error that matches ErrFailureItemNotFound, a state that is not one of the
// four with one that matches ErrFailureStateUnknown, a fixing change with no epic, or an epic with any other state,
// with one that matches ErrFailureEpicState, a fixing epic that does not exist with one that matches ErrNoEpic, and a
// maker whose design and delegation are not a pair design_delegations holds with one that matches
// ErrFailureDelegationNotFound. A maker that names neither a design nor a delegation names none.
func (s *Store) SetFailure(ctx context.Context, id int64, change FailureStateChange, at time.Time) error {
	if !validFailureState(change.State) {
		return fmt.Errorf("failure state %q: %w", change.State, ErrFailureStateUnknown)
	}
	switch {
	case change.State == FailureFixing && change.Epic == "":
		return fmt.Errorf("failure fixing names no epic: %w", ErrFailureEpicState)
	case change.State != FailureFixing && change.Epic != "":
		return fmt.Errorf("failure state %s names epic %s: %w", change.State, change.Epic, ErrFailureEpicState)
	}
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		item, err := queries.GetFailureItem(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("failure item %d: %w", id, ErrFailureItemNotFound)
		}
		if err != nil {
			return fmt.Errorf("read failure item %d: %w", id, err)
		}
		fixingEpic, err := fixingEpicOf(ctx, queries, change, item.FixingEpic)
		if err != nil {
			return err
		}
		if err = queries.SetFailureItem(ctx, sqlcgen.SetFailureItemParams{
			State: change.State, Words: change.Words, Changed: at.Unix(), FixingEpic: fixingEpic,
			Maker: change.Maker.Kind, MakerQuote: change.Maker.Quote, MakerReason: change.Maker.Reason,
			MakerSession: change.Maker.Session, MakerDesign: change.Maker.Design,
			MakerDelegation: change.Maker.Delegation, ID: id,
		}); err != nil {
			return fmt.Errorf("set state of failure item %d: %w", id, err)
		}
		return nil
	})
}

// fixingEpicOf returns the fixing epic a change to change's state stores, read with queries: change's epic for a fixing
// change, which must be an epic the store holds, and kept otherwise. It also checks the maker's delegation, as
// requireDelegation does, and returns an error for either refusal.
func fixingEpicOf(
	ctx context.Context, queries *sqlcgen.Queries, change FailureStateChange, kept string,
) (string, error) {
	fixing := kept
	if change.State == FailureFixing {
		if err := requireEpic(ctx, queries, change.Epic); err != nil {
			return "", err
		}
		fixing = change.Epic
	}
	if err := requireDelegation(ctx, queries, change.Maker); err != nil {
		return "", err
	}
	return fixing, nil
}

// requireDelegation returns an error that matches ErrFailureDelegationNotFound unless maker names neither a design nor
// a delegation, or names a design and a delegation seq that design_delegations holds, read with queries.
func requireDelegation(ctx context.Context, queries *sqlcgen.Queries, maker FailureMaker) error {
	if maker.Design == "" && maker.Delegation == 0 {
		return nil
	}
	_, err := queries.GetDesignDelegation(ctx, sqlcgen.GetDesignDelegationParams{
		Design: maker.Design, Seq: maker.Delegation,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("design %s delegation %d: %w", maker.Design, maker.Delegation, ErrFailureDelegationNotFound)
	}
	if err != nil {
		return fmt.Errorf("read delegation %d of design %s: %w", maker.Delegation, maker.Design, err)
	}
	return nil
}

// readFailureLedger runs read on the store's read pool in one read transaction, so the reads it makes see one state of
// the ledger.
func (s *Store) readFailureLedger(ctx context.Context, read func(queries *sqlcgen.Queries) error) error {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin failure ledger read: %w", err)
	}
	if err = read(sqlcgen.New(tx)); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("end failure ledger read: %w", err)
	}
	return nil
}

// failureItemsOf returns rows as items, each with its occurrence count and newest occurrence, read with queries. It is
// empty, not nil, for no rows.
func failureItemsOf(ctx context.Context, queries *sqlcgen.Queries, rows []sqlcgen.FailureItem) ([]FailureItem, error) {
	items := make([]FailureItem, 0, len(rows))
	for _, row := range rows {
		item, err := failureItemWithOccurrences(ctx, queries, row)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

// failureItemWithOccurrences returns row as an item, with its occurrence count and newest occurrence read with queries.
func failureItemWithOccurrences(
	ctx context.Context,
	queries *sqlcgen.Queries,
	row sqlcgen.FailureItem,
) (FailureItem, error) {
	item := failureItemOf(row)
	if row.MakerDelegation != 0 {
		delegation, err := queries.GetDesignDelegation(ctx, sqlcgen.GetDesignDelegationParams{
			Design: row.MakerDesign, Seq: row.MakerDelegation,
		})
		if err != nil {
			return FailureItem{}, fmt.Errorf("read delegation %d of design %s of failure item %d: %w",
				row.MakerDelegation, row.MakerDesign, row.ID, err)
		}
		item.Maker.DelegationWords = delegation.Message
	}
	count, err := queries.CountFailureOccurrences(ctx, row.ID)
	if err != nil {
		return FailureItem{}, fmt.Errorf("count occurrences of failure item %d: %w", row.ID, err)
	}
	item.Occurrences = int(count)
	newest, err := queries.GetNewestFailureOccurrence(ctx, row.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return FailureItem{}, fmt.Errorf("read newest occurrence of failure item %d: %w", row.ID, err)
	}
	if err == nil {
		item.Newest = failureOccurrenceOf(newest)
	}
	return item, nil
}

// failureItemOf returns row as an item, without its occurrences.
func failureItemOf(row sqlcgen.FailureItem) FailureItem {
	return FailureItem{
		ID:         row.ID,
		Repository: row.Repository,
		Identity: FailureIdentity{
			Package: row.Package, Test: row.Test, File: row.File, Sign: row.Sign, Kind: row.Kind,
			Description: row.Description,
		},
		State:      row.State,
		Words:      row.Words,
		FixingEpic: row.FixingEpic,
		Maker: FailureMaker{
			Kind: row.Maker, Quote: row.MakerQuote, Reason: row.MakerReason, Session: row.MakerSession,
			Design: row.MakerDesign, Delegation: row.MakerDelegation,
		},
		Created: time.Unix(row.Created, 0),
		Changed: time.Unix(row.Changed, 0),
	}
}

// failureOccurrenceOf returns row as an occurrence.
func failureOccurrenceOf(row sqlcgen.FailureOccurrence) FailureOccurrence {
	return FailureOccurrence{
		ID: row.ID, Item: row.Item, Epic: row.Epic, Source: row.Source, Commit: row.CommitID, Ruling: row.Ruling,
		KeyLines: row.KeyLines, Description: row.Description, Created: time.Unix(row.Created, 0),
	}
}
