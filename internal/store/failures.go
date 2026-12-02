package store

import (
	"context"
	"errors"
	"fmt"
	"time"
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

// FailureRecord is one occurrence of a failure an epic's gate reported and the epic did not cause: the epic whose gate
// reported it, the source it was reported from, the commit it ran on, the ruling, the key lines that name it and the
// identity it is keyed by.
type FailureRecord struct {
	// Epic is the epic whose gate reported the failure; its repository is the one the failure is recorded under.
	Epic string
	// Source is where the failure was reported from; a source reports an item once.
	Source string
	// Commit is the commit the gate ran on.
	Commit string
	// Ruling is what the triage ruled the failure, FailureRulingBase or FailureRulingUpkeep, or a triage verdict.
	Ruling string
	// KeyLines are the lines that name the failure in the gate's output.
	KeyLines string
	// Item is the id of the ledger item the occurrence is recorded under. RecordFailure finds or makes that item from
	// Identity, so a caller leaves Item zero.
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
	// Epic is the epic whose gate reported the failure.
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
	// Occurrences is how many occurrences the item has.
	Occurrences int
	// Newest is the item's newest occurrence; zero when it has none.
	Newest FailureOccurrence
	// Created is when the item was first recorded.
	Created time.Time
	// Changed is when the item last changed.
	Changed time.Time
}

// failureUnsupported is the error a stub method returns. It names the method and wraps errors.ErrUnsupported.
func failureUnsupported(method string) error {
	return fmt.Errorf("failure ledger: %s: %w", method, errors.ErrUnsupported)
}

// LedgerRepository returns the repository epic belongs to, which is the repository its failures are recorded under. It
// is a stub: it fails with an error that wraps errors.ErrUnsupported.
func (s *Store) LedgerRepository(_ context.Context, _ string) (string, error) {
	return "", failureUnsupported("LedgerRepository")
}

// RecordFailure records one occurrence of a failure at time at under the repository of rec's epic. It finds the ledger
// item of rec.Identity there, or makes it, and stores the occurrence unless rec.Source already reported that item. It
// is a stub: it fails with an error that wraps errors.ErrUnsupported.
func (s *Store) RecordFailure(_ context.Context, _ FailureRecord, _ time.Time) error {
	return failureUnsupported("RecordFailure")
}

// OpenFailureItems returns the items of repository that are in state FailureOpen, most recently changed first. It is a
// stub: it fails with an error that wraps errors.ErrUnsupported.
func (s *Store) OpenFailureItems(_ context.Context, _ string) ([]FailureItem, error) {
	return []FailureItem{}, failureUnsupported("OpenFailureItems")
}

// FailureItems returns the items of repository, most recently changed first, or of every repository when repository is
// empty. It is a stub: it fails with an error that wraps errors.ErrUnsupported.
func (s *Store) FailureItems(_ context.Context, _ string) ([]FailureItem, error) {
	return []FailureItem{}, failureUnsupported("FailureItems")
}

// FailureItemOccurrences returns the item with id and its occurrences, oldest first. It fails with
// ErrFailureItemNotFound when no item has that id. It is a stub: it fails with an error that wraps
// errors.ErrUnsupported.
func (s *Store) FailureItemOccurrences(_ context.Context, id int64) (FailureItem, []FailureOccurrence, error) {
	return FailureItem{ID: id}, []FailureOccurrence{}, failureUnsupported("FailureItemOccurrences")
}

// SetFailureState moves the item with id to state, with the words given, at time at. It fails with
// ErrFailureItemNotFound when no item has that id. It is a stub: it fails with an error that wraps
// errors.ErrUnsupported.
func (s *Store) SetFailureState(_ context.Context, _ int64, _, _ string, _ time.Time) error {
	return failureUnsupported("SetFailureState")
}
