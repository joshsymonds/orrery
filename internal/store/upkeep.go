package store

import (
	"errors"
	"time"
)

// The kinds of an upkeep notice, the values of upkeep_notices' kind column.
const (
	// UpkeepNoticeDraftFailed is a notice that a drafting run failed to make an upkeep epic.
	UpkeepNoticeDraftFailed = "draft_failed"
	// UpkeepNoticeSetAside is a notice that the drafting pass set a failure item aside.
	UpkeepNoticeSetAside = "set_aside"
	// UpkeepNoticeEpicCreated is a notice that the drafting pass made an upkeep epic.
	UpkeepNoticeEpicCreated = "epic_created"
)

// The outcomes of a drafting run, the values of upkeep_drafts' outcome column. A run's outcome is "" until it ends.
const (
	// UpkeepDraftStarted is the outcome of a run that made an upkeep epic.
	UpkeepDraftStarted = "started"
	// UpkeepDraftNone is the outcome of a run that found nothing to start.
	UpkeepDraftNone = "none"
	// UpkeepDraftFailed is the outcome of a run that failed.
	UpkeepDraftFailed = "failed"
)

// ErrUpkeepGranted is returned when a repository already holds a live upkeep authorization and another is granted.
var ErrUpkeepGranted = errors.New("upkeep already granted")

// ErrNoUpkeepAuthorization is returned when a repository holds no live upkeep authorization to revoke.
var ErrNoUpkeepAuthorization = errors.New("no live upkeep authorization")

// UpkeepAuthorization is the owner's standing authorization for one repository's failure ledger, granted with Words.
// Granted is when it was granted. Revoked is when it was revoked, zero while it is live, and RevokeWords are the words
// it was revoked with. Epics are the upkeep epics made under it.
type UpkeepAuthorization struct {
	ID         int64
	Repository string
	Words      string
	Granted    time.Time
	Revoked    time.Time
	// RevokeWords are the words the authorization was revoked with, "" while it is live.
	RevokeWords string
	Epics       []UpkeepEpic
}

// UpkeepEpic is an ordinary epic the drafting pass made for one repository under an upkeep authorization, to fix the
// failure ledger Items. Created is when it was made. Settled is when its end was seen, zero until then, and
// SettledPhase is the phase it ended in.
type UpkeepEpic struct {
	Epic          string
	Repository    string
	Authorization int64
	Items         []int64
	Created       time.Time
	Settled       time.Time
	SettledPhase  string
}

// UpkeepDraft is one run of the drafting pass over a repository, identified by Step, under the upkeep authorization
// Authorization and against the ledger mark Mark. Started is when the run began and Ended is when it ended, zero while
// it runs. Outcome is one of the UpkeepDraft constants, "" while it runs, and Why says why.
type UpkeepDraft struct {
	Step          string
	Repository    string
	Authorization int64
	Mark          string
	Started       time.Time
	Ended         time.Time
	Outcome       string
	Why           string
}

// UpkeepSetAside is a failure item the drafting pass set aside for Reason, by the step Step, at At. Since are the
// occurrences the item was reported with after it was set aside.
type UpkeepSetAside struct {
	Item   FailureItem
	Reason string
	Step   string
	At     time.Time
	Since  []FailureOccurrence
}

// UpkeepNotice is a notice the upkeep pass routes to the owner: its id, repository, kind (one of the UpkeepNotice
// constants), the epic it is about, the failure items it names, what it says, when it was made, and when it was told to
// the owner, zero while it is untold.
type UpkeepNotice struct {
	ID         int64
	Repository string
	Kind       string
	Epic       string
	Items      []int64
	Text       string
	At         time.Time
	Told       time.Time
}
