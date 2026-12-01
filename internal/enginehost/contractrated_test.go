package enginehost

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The contract, the sessions and the times the rating tests use. They are invented, and the times are fixed unix seconds,
// so no test reads the clock.
const (
	ratedContract     = "synthetic-repo/rated"
	ratedProposer     = "synthetic-session-proposer"
	ratedReviser      = "synthetic-session-reviser"
	ratedConversation = "synthetic-session-conversation"
	ratedAtOne        = int64(1_700_000_100)
	ratedAtTwo        = int64(1_700_000_200)
	ratedAtThree      = int64(1_700_000_300)
	ratedAtFour       = int64(1_700_000_400)
)

// ratedFailureOf returns the failure row id, with its text, rating, verb and response.
func ratedFailureOf(id, text, rating, verb, response string) *v1.EpicFailure {
	return &v1.EpicFailure{Id: id, Text: text, Rating: rating, Verb: verb, Response: response}
}

// ratedBody returns the protobuf JSON of a contract body that holds failures.
func ratedBody(t *testing.T, failures ...*v1.EpicFailure) string {
	t.Helper()
	encoded, err := protojson.Marshal(&v1.EpicContract{Id: ratedContract, Failures: failures})
	if err != nil {
		t.Fatalf("Marshal body: %v", err)
	}
	return string(encoded)
}

// ratedValue returns failure in protobuf JSON, the value a write of its row stores.
func ratedValue(t *testing.T, failure *v1.EpicFailure) string {
	t.Helper()
	encoded, err := protojson.Marshal(failure)
	if err != nil {
		t.Fatalf("Marshal failure: %v", err)
	}
	return string(encoded)
}

// ratedVersionOf returns the stored version number of body, written by writer with words at at.
func ratedVersionOf(number int64, body, writer, words string, at int64) store.ContractVersion {
	return store.ContractVersion{Version: number, Body: body, Writer: writer, Words: words, At: at}
}

// ratedRecord returns the record of the rated contract, with versions oldest first.
func ratedRecord(versions ...store.ContractVersion) store.ContractRecord {
	return store.ContractRecord{ContractListing: store.ContractListing{ID: ratedContract}, Versions: versions}
}

// ratedWorkingOf returns the working copy of the rated contract over its version 1, with body.
func ratedWorkingOf(body string) store.ContractWorkingCopy {
	return store.ContractWorkingCopy{ContractWorking: store.ContractWorking{
		Contract: ratedContract, Version: 1, Body: body,
	}}
}

// ratedOf returns the rated failures of record and its working copy, as RatedFailures gives them.
func ratedOf(
	t *testing.T,
	record store.ContractRecord,
	working store.ContractWorkingCopy,
	hasWorking bool,
	writes []store.ContractRowWrite,
) []*v1.StageFailureRated {
	t.Helper()
	got, err := RatedFailures(record, working, hasWorking, writes)
	if err != nil {
		t.Fatalf("RatedFailures: %v", err)
	}
	return got
}

// assertRatedBy fails t unless got holds exactly the failures want holds, in order.
func assertRatedBy(t *testing.T, got, want []*v1.StageFailureRated) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("rated = %v, want %v", got, want)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Fatalf("rated[%d] = %v, want %v", i, got[i], want[i])
		}
	}
}

// firstHeldRated returns the StageFailureRated of each row in rows that version first held, as a whole version names it:
// seq 0, no maker, and the version's number, writer, words and time.
func firstHeldRated(version *v1.ContractVersion, rows ...string) []*v1.StageFailureRated {
	rated := make([]*v1.StageFailureRated, 0, len(rows))
	for _, row := range rows {
		rated = append(rated, &v1.StageFailureRated{
			Row: row, Version: version.GetVersion(), Writer: version.GetWriter(), Words: version.GetWords(),
			At: version.GetTime(),
		})
	}
	return rated
}

// TestContractFailureRatedByFirstProposalNamesProposer checks that a failure first held by version 1, with no row write,
// is rated by version 1: seq 0, no maker, and the proposer's session, words and time.
func TestContractFailureRatedByFirstProposalNamesProposer(t *testing.T) {
	t.Parallel()
	body := ratedBody(t, ratedFailureOf("F1", "Synthetic failure.", "serious", "", "prevent"))
	record := ratedRecord(ratedVersionOf(1, body, ratedProposer, "Synthetic proposal.", ratedAtOne))

	got := ratedOf(t, record, store.ContractWorkingCopy{}, false, nil)
	assertRatedBy(t, got, []*v1.StageFailureRated{
		{Row: "F1", Version: 1, Writer: ratedProposer, Words: "Synthetic proposal.", At: ratedAtOne},
	})
}

// TestContractFailureRatedByOwnerRowWriteNamesOwnerAndWords checks that a row write that changes a failure's rating names
// the write: its seq, its version, its maker with the quote, the session that stored it, its words and its time.
func TestContractFailureRatedByOwnerRowWriteNamesOwnerAndWords(t *testing.T) {
	t.Parallel()
	record := ratedRecord(ratedVersionOf(1,
		ratedBody(t, ratedFailureOf("F1", "Synthetic failure.", "serious", "", "prevent")),
		ratedProposer, "Synthetic proposal.", ratedAtOne))
	minor := ratedFailureOf("F1", "Synthetic failure.", "minor", "", "prevent")
	working := ratedWorkingOf(ratedBody(t, minor))
	writes := []store.ContractRowWrite{{
		Contract: ratedContract, Seq: 1, Version: 1, Row: "F1", Action: store.RowActionWrite,
		Words: "Minor is fine.", Maker: store.StageMakerOwnerConversation, Quote: "Minor is fine.",
		Session: ratedConversation, At: ratedAtTwo, Value: ratedValue(t, minor), Rated: true,
	}}

	got := ratedOf(t, record, working, true, writes)
	assertRatedBy(t, got, []*v1.StageFailureRated{{
		Row: "F1", Seq: 1, Version: 1,
		Maker:  &v1.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: "Minor is fine."},
		Writer: ratedConversation, Words: "Minor is fine.", At: ratedAtTwo,
	}})
}

// TestContractFailureRatedByMakerKindsReadAsWritten checks that a rating write names the maker it stored, whatever its
// kind: owner_serve and owner_conversation read as the owner, a conversation carries its reason and delegation, and a
// write the session made on its own account names an empty maker.
func TestContractFailureRatedByMakerKindsReadAsWritten(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		maker   store.StageMaker
		session string
		want    *v1.StageMaker
	}{
		{
			name:    "owner_serve",
			maker:   store.StageMaker{Kind: store.StageMakerOwnerServe},
			want:    &v1.StageMaker{Kind: store.StageMakerOwnerServe},
			session: "",
		},
		{
			name:    "owner_conversation",
			maker:   store.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: "Serious, not severe."},
			session: ratedConversation,
			want:    &v1.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: "Serious, not severe."},
		},
		{
			name: "conversation",
			maker: store.StageMaker{
				Kind: store.StageMakerConversation, Reason: "The owner left it to us.",
				Delegation: "Rate the failures.",
			},
			session: ratedConversation,
			want: &v1.StageMaker{
				Kind: store.StageMakerConversation, Reason: "The owner left it to us.",
				Delegation: "Rate the failures.",
			},
		},
		{
			name:    "own account",
			maker:   store.StageMaker{},
			session: ratedConversation,
			want:    &v1.StageMaker{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			record := ratedRecord(ratedVersionOf(1,
				ratedBody(t, ratedFailureOf("F1", "Synthetic failure.", "serious", "", "prevent")),
				ratedProposer, "Synthetic proposal.", ratedAtOne))
			severe := ratedFailureOf("F1", "Synthetic failure.", "severe", "", "prevent")
			writes := []store.ContractRowWrite{{
				Contract: ratedContract, Seq: 1, Version: 1, Row: "F1", Action: store.RowActionWrite,
				Maker: tc.maker.Kind, Quote: tc.maker.Quote, MakerReason: tc.maker.Reason,
				Delegation: tc.maker.Delegation, Session: tc.session, Words: "Rate it.", At: ratedAtTwo,
				Value: ratedValue(t, severe), Rated: true,
			}}

			got := ratedOf(t, record, ratedWorkingOf(ratedBody(t, severe)), true, writes)
			assertRatedBy(t, got, []*v1.StageFailureRated{{
				Row: "F1", Seq: 1, Version: 1, Maker: tc.want, Writer: tc.session, Words: "Rate it.", At: ratedAtTwo,
			}})
		})
	}
}

// TestContractFailureRatedByRevisionChangingRatingNamesReviser checks that a revision which changes a rating after the
// owner's row write names the reviser, as a whole version, with its writer, words and time.
func TestContractFailureRatedByRevisionChangingRatingNamesReviser(t *testing.T) {
	t.Parallel()
	minor := ratedFailureOf("F1", "Synthetic failure.", "minor", "", "prevent")
	record := ratedRecord(
		ratedVersionOf(1, ratedBody(t, ratedFailureOf("F1", "Synthetic failure.", "serious", "", "prevent")),
			ratedProposer, "Synthetic proposal.", ratedAtOne),
		ratedVersionOf(2, ratedBody(t, ratedFailureOf("F1", "Synthetic failure.", "severe", "", "prevent")),
			ratedReviser, "Synthetic revision.", ratedAtThree),
	)
	writes := []store.ContractRowWrite{{
		Contract: ratedContract, Seq: 1, Version: 1, Row: "F1", Action: store.RowActionWrite,
		Maker: store.StageMakerOwnerConversation, Quote: "Minor is fine.", Session: ratedConversation,
		Words: "Minor is fine.", At: ratedAtTwo, Value: ratedValue(t, minor), Rated: true,
	}}

	got := ratedOf(t, record, store.ContractWorkingCopy{}, false, writes)
	assertRatedBy(t, got, []*v1.StageFailureRated{
		{Row: "F1", Version: 2, Writer: ratedReviser, Words: "Synthetic revision.", At: ratedAtThree},
	})
}

// TestContractFailureRatedByRevisionWithoutWriteNamesReviser checks that with no row write at all, a version whose
// failure differs from the version before it in its rating, verb or response names its writer. The table changes one of
// the three in version 2 and leaves the others as they were.
func TestContractFailureRatedByRevisionWithoutWriteNamesReviser(t *testing.T) {
	t.Parallel()
	first := ratedFailureOf("F1", "Synthetic failure.", "serious", "prevent", "Synthetic response.")
	cases := map[string]*v1.EpicFailure{
		"rating": ratedFailureOf("F1", "Synthetic failure.", "severe", "prevent", "Synthetic response."),
		"verb":   ratedFailureOf("F1", "Synthetic failure.", "serious", "reduce", "Synthetic response."),
		"response": ratedFailureOf(
			"F1", "Synthetic failure.", "serious", "prevent", "A changed response."),
	}
	for name, revised := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			record := ratedRecord(
				ratedVersionOf(1, ratedBody(t, first), ratedProposer, "Synthetic proposal.", ratedAtOne),
				ratedVersionOf(2, ratedBody(t, revised), ratedReviser, "Synthetic revision.", ratedAtTwo),
			)
			got := ratedOf(t, record, store.ContractWorkingCopy{}, false, nil)
			assertRatedBy(t, got, []*v1.StageFailureRated{
				{Row: "F1", Version: 2, Writer: ratedReviser, Words: "Synthetic revision.", At: ratedAtTwo},
			})
		})
	}
}

// TestContractFailureRatedByRevisionKeepingRatingAfterOwnerNamesOwner checks that a proposed working copy whose failure
// keeps the owner's rating names the owner's write, not the version that proposed it, while the owner's write stays the
// newest rating. The version the working copy proposes is written by its proposer.
func TestContractFailureRatedByRevisionKeepingRatingAfterOwnerNamesOwner(t *testing.T) {
	t.Parallel()
	minor := ratedFailureOf("F1", "Synthetic failure.", "minor", "", "prevent")
	record := ratedRecord(
		ratedVersionOf(1, ratedBody(t, ratedFailureOf("F1", "Synthetic failure.", "serious", "", "prevent")),
			ratedProposer, "Synthetic proposal.", ratedAtOne),
		ratedVersionOf(2, ratedBody(t, minor), ratedProposer, "Propose the working copy.", ratedAtThree),
	)
	writes := []store.ContractRowWrite{{
		Contract: ratedContract, Seq: 1, Version: 1, Row: "F1", Action: store.RowActionWrite,
		Maker: store.StageMakerOwnerConversation, Quote: "Minor is fine.", Session: ratedConversation,
		Words: "Minor is fine.", At: ratedAtTwo, Value: ratedValue(t, minor), Rated: true,
	}}

	got := ratedOf(t, record, store.ContractWorkingCopy{}, false, writes)
	assertRatedBy(t, got, []*v1.StageFailureRated{{
		Row: "F1", Seq: 1, Version: 1,
		Maker:  &v1.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: "Minor is fine."},
		Writer: ratedConversation, Words: "Minor is fine.", At: ratedAtTwo,
	}})
}

// TestContractFailureRatedByTextOnlyWriteDoesNotRate checks that a row write which changes only a failure's text does not
// set its rating: the failure stays rated by the version that first held it, whatever the working copy's text says.
func TestContractFailureRatedByTextOnlyWriteDoesNotRate(t *testing.T) {
	t.Parallel()
	record := ratedRecord(ratedVersionOf(1,
		ratedBody(t, ratedFailureOf("F1", "Synthetic failure.", "serious", "", "prevent")),
		ratedProposer, "Synthetic proposal.", ratedAtOne))
	reworded := ratedFailureOf("F1", "Synthetic failure, reworded.", "serious", "", "prevent")
	writes := []store.ContractRowWrite{{
		Contract: ratedContract, Seq: 1, Version: 1, Row: "F1", Action: store.RowActionWrite,
		Words: "Reword it.", Session: ratedConversation, At: ratedAtTwo, Value: ratedValue(t, reworded),
	}}

	got := ratedOf(t, record, ratedWorkingOf(ratedBody(t, reworded)), true, writes)
	assertRatedBy(t, got, []*v1.StageFailureRated{
		{Row: "F1", Version: 1, Writer: ratedProposer, Words: "Synthetic proposal.", At: ratedAtOne},
	})
}

// TestContractFailureRatedByNewestRatingWriteWins checks that of several rating writes of one row, the newest names the
// rating, with its own maker.
func TestContractFailureRatedByNewestRatingWriteWins(t *testing.T) {
	t.Parallel()
	record := ratedRecord(ratedVersionOf(1,
		ratedBody(t, ratedFailureOf("F1", "Synthetic failure.", "serious", "", "prevent")),
		ratedProposer, "Synthetic proposal.", ratedAtOne))
	minor := ratedFailureOf("F1", "Synthetic failure.", "minor", "", "prevent")
	severe := ratedFailureOf("F1", "Synthetic failure.", "severe", "", "prevent")
	writes := []store.ContractRowWrite{
		{
			Contract: ratedContract, Seq: 1, Version: 1, Row: "F1", Action: store.RowActionWrite,
			Maker: store.StageMakerOwnerConversation, Quote: "Minor is fine.", Session: ratedConversation,
			Words: "Minor is fine.", At: ratedAtTwo, Value: ratedValue(t, minor), Rated: true,
		},
		{
			Contract: ratedContract, Seq: 2, Version: 1, Row: "F1", Action: store.RowActionWrite,
			Maker: store.StageMakerConversation, MakerReason: "Severe after the review.",
			Delegation: "Rate the failures.", Session: ratedConversation, Words: "Severe.", At: ratedAtThree,
			Value: ratedValue(t, severe), Rated: true,
		},
	}

	got := ratedOf(t, record, ratedWorkingOf(ratedBody(t, severe)), true, writes)
	assertRatedBy(t, got, []*v1.StageFailureRated{{
		Row: "F1", Seq: 2, Version: 1,
		Maker: &v1.StageMaker{
			Kind: store.StageMakerConversation, Reason: "Severe after the review.", Delegation: "Rate the failures.",
		},
		Writer: ratedConversation, Words: "Severe.", At: ratedAtThree,
	}})
}

// TestContractFailureRatedByAddedRowNamesAdder checks that a row the working copy adds, which no version holds, is rated
// by the write that added it, and that the failure a version first held keeps its version as the rater.
func TestContractFailureRatedByAddedRowNamesAdder(t *testing.T) {
	t.Parallel()
	record := ratedRecord(ratedVersionOf(1,
		ratedBody(t, ratedFailureOf("F1", "Synthetic failure.", "serious", "", "prevent")),
		ratedProposer, "Synthetic proposal.", ratedAtOne))
	added := ratedFailureOf("F2", "Synthetic second failure.", "minor", "accept", "Synthetic accepted response.")
	working := ratedWorkingOf(ratedBody(t,
		ratedFailureOf("F1", "Synthetic failure.", "serious", "", "prevent"), added))
	writes := []store.ContractRowWrite{{
		Contract: ratedContract, Seq: 1, Version: 1, Row: "F2", Action: store.RowActionWrite,
		Maker: store.StageMakerOwnerServe, Session: "", Words: "Add the second.", At: ratedAtTwo,
		Value: ratedValue(t, added), Rated: true,
	}}

	got := ratedOf(t, record, working, true, writes)
	assertRatedBy(t, got, []*v1.StageFailureRated{
		{Row: "F1", Version: 1, Writer: ratedProposer, Words: "Synthetic proposal.", At: ratedAtOne},
		{Row: "F2", Seq: 1, Version: 1, Maker: &v1.StageMaker{Kind: store.StageMakerOwnerServe},
			Words: "Add the second.", At: ratedAtTwo},
	})
}

// TestContractFailureRatedByOnlyCurrentBodyRowsServe checks that a failure the current body does not hold is not served,
// that a removal does not rate, and that a row no version holds and no write made serves none.
func TestContractFailureRatedByOnlyCurrentBodyRowsServe(t *testing.T) {
	t.Parallel()
	record := ratedRecord(ratedVersionOf(1, ratedBody(t,
		ratedFailureOf("F1", "Synthetic failure.", "serious", "", "prevent"),
		ratedFailureOf("F2", "Synthetic second failure.", "minor", "", "accept")),
		ratedProposer, "Synthetic proposal.", ratedAtOne))
	// The working copy holds F1 and a failure F3 that no version holds and no write made, and F2 is removed.
	working := ratedWorkingOf(ratedBody(t,
		ratedFailureOf("F1", "Synthetic failure.", "serious", "", "prevent"),
		ratedFailureOf("F3", "Synthetic third failure.", "minor", "", "accept")))
	writes := []store.ContractRowWrite{{
		Contract: ratedContract, Seq: 1, Version: 1, Row: "F2", Action: store.RowActionRemove,
		Session: ratedConversation, Words: "Strike the second.", At: ratedAtTwo,
	}}

	got := ratedOf(t, record, working, true, writes)
	assertRatedBy(t, got, []*v1.StageFailureRated{
		{Row: "F1", Version: 1, Writer: ratedProposer, Words: "Synthetic proposal.", At: ratedAtOne},
	})
}

// TestContractFailureRatedByReaddedRowNamesReadder checks that a failure a version drops and a later version holds again
// is rated by that later version, since the version before it did not hold the row. With no working copy, the newest
// version's body is the current one.
func TestContractFailureRatedByReaddedRowNamesReadder(t *testing.T) {
	t.Parallel()
	record := ratedRecord(
		ratedVersionOf(1, ratedBody(t, ratedFailureOf("F1", "Synthetic failure.", "serious", "", "prevent")),
			ratedProposer, "Synthetic proposal.", ratedAtOne),
		ratedVersionOf(2, ratedBody(t), ratedReviser, "Drop the failure.", ratedAtTwo),
		ratedVersionOf(3, ratedBody(t, ratedFailureOf("F1", "Synthetic failure.", "serious", "", "prevent")),
			ratedConversation, "Hold the failure again.", ratedAtFour),
	)

	got := ratedOf(t, record, store.ContractWorkingCopy{}, false, nil)
	assertRatedBy(t, got, []*v1.StageFailureRated{
		{Row: "F1", Version: 3, Writer: ratedConversation, Words: "Hold the failure again.", At: ratedAtFour},
	})
}

// TestContractFailureRatedByUndecodableRecordIsRefused checks that a stored body, or a rating write's value, that does
// not decode is an error rather than a rating.
func TestContractFailureRatedByUndecodableRecordIsRefused(t *testing.T) {
	t.Parallel()
	good := ratedBody(t, ratedFailureOf("F1", "Synthetic failure.", "serious", "", "prevent"))
	cases := map[string]struct {
		record  store.ContractRecord
		working store.ContractWorkingCopy
		hasWork bool
		writes  []store.ContractRowWrite
	}{
		"version body": {
			record: ratedRecord(ratedVersionOf(1, "{", ratedProposer, "Synthetic proposal.", ratedAtOne)),
		},
		"working body": {
			record:  ratedRecord(ratedVersionOf(1, good, ratedProposer, "Synthetic proposal.", ratedAtOne)),
			working: ratedWorkingOf("{"),
			hasWork: true,
		},
		// Version 2 is compared with the rating write of version 1, whose value is what does not decode.
		"rating value": {
			record: ratedRecord(
				ratedVersionOf(1, good, ratedProposer, "Synthetic proposal.", ratedAtOne),
				ratedVersionOf(2, good, ratedReviser, "Synthetic revision.", ratedAtTwo),
			),
			writes: []store.ContractRowWrite{{
				Contract: ratedContract, Seq: 1, Version: 1, Row: "F1", Action: store.RowActionWrite,
				Value: "{", Rated: true,
			}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := RatedFailures(tc.record, tc.working, tc.hasWork, tc.writes)
			if err == nil || !strings.Contains(err.Error(), "decode") {
				t.Fatalf("RatedFailures error = %v, want a decode error", err)
			}
		})
	}
}
