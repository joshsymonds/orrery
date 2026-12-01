package enginehost

import (
	"fmt"
	"math"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// ratedVersion is a stored version of a contract with its body decoded.
type ratedVersion struct {
	store.ContractVersion
	body *v1.EpicContract
}

// failureRating is what rates an F row: the failure's rating, its verb and its response.
type failureRating struct {
	rating, verb, response string
}

// RatedFailures returns the StageFailureRated of each F row of a contract's current body, in the order the body holds
// them. The current body is the working copy's when hasWorking, and else the newest version's. A row is rated by whichever
// came last of two things. The first is the newest row write of the row that set its rating, which names that write's seq,
// version, maker, session as the writer, words and time. The second is the latest version that rated the row: a version
// that holds the row where the version before it does not (so a row a version drops and a later one holds again is rated
// by that later one), or whose rating, verb or response differs from the values the newest earlier rating write of the
// row stored, or, when no earlier rating write stored any, from the version before it. Such a version names its number,
// its writer, words and time, with seq 0 and no maker. A row neither did serves none.
//
// writes are the contract's row writes, oldest first. A body or value that does not decode is an error.
func RatedFailures(
	record store.ContractRecord,
	working store.ContractWorkingCopy,
	hasWorking bool,
	writes []store.ContractRowWrite,
) ([]*v1.StageFailureRated, error) {
	if !hasWorking && len(record.Versions) == 0 {
		return nil, nil
	}
	versions := make([]ratedVersion, 0, len(record.Versions))
	for _, version := range record.Versions {
		body, err := decodeRatedBody(version.Body)
		if err != nil {
			return nil, fmt.Errorf("version %d of contract %s: %w", version.Version, record.ID, err)
		}
		versions = append(versions, ratedVersion{ContractVersion: version, body: body})
	}
	current, err := currentRatedBody(record.ID, working, hasWorking, versions)
	if err != nil {
		return nil, err
	}
	var rated []*v1.StageFailureRated
	for _, failure := range current.GetFailures() {
		entry, ok, rateErr := ratedFailure(failure.GetId(), versions, writes)
		if rateErr != nil {
			return nil, fmt.Errorf("rating of %s of contract %s: %w", failure.GetId(), record.ID, rateErr)
		}
		if ok {
			rated = append(rated, entry)
		}
	}
	return rated, nil
}

// currentRatedBody returns the body a contract's current state holds: the working copy's when hasWorking, and else the
// newest version's, which versions holds at least one of when no working copy does.
func currentRatedBody(
	id string,
	working store.ContractWorkingCopy,
	hasWorking bool,
	versions []ratedVersion,
) (*v1.EpicContract, error) {
	if !hasWorking {
		return versions[len(versions)-1].body, nil
	}
	body, err := decodeRatedBody(working.Body)
	if err != nil {
		return nil, fmt.Errorf("working copy of contract %s: %w", id, err)
	}
	return body, nil
}

// decodeRatedBody returns the EpicContract a stored body holds, decoded from protobuf JSON.
func decodeRatedBody(body string) (*v1.EpicContract, error) {
	var contract v1.EpicContract
	if err := protojson.Unmarshal([]byte(body), &contract); err != nil {
		return nil, fmt.Errorf("decode body: %w", err)
	}
	return &contract, nil
}

// ratedFailure returns the StageFailureRated of the F row id, from whichever came last of the newest write that set its
// rating and the latest version that rated it. ok is false when neither did. A write came after a version when the write's
// version is that version or a later one, since a write is made against the version it follows.
func ratedFailure(
	id string,
	versions []ratedVersion,
	writes []store.ContractRowWrite,
) (*v1.StageFailureRated, bool, error) {
	latest, err := latestRatedVersion(id, versions, writes)
	if err != nil {
		return nil, false, err
	}
	write := newestRatedWrite(id, writes, math.MaxInt64)
	switch {
	case write != nil && (latest == nil || write.Version >= latest.Version):
		return ratedByWrite(write), true, nil
	case latest != nil:
		return ratedByVersion(id, latest), true, nil
	default:
		return nil, false, nil
	}
}

// latestRatedVersion returns the newest version that rated the F row id, or nil when none did. A version rates the row
// when it holds the row and the version before it does not, or when the row's rating, verb or response differs from the
// values the newest rating write of the row made before this version stored. When no such write exists, the version is
// compared with the version before it.
func latestRatedVersion(id string, versions []ratedVersion, writes []store.ContractRowWrite) (*ratedVersion, error) {
	var latest *ratedVersion
	for i := range versions {
		version := &versions[i]
		failure := failureIn(version.body, id)
		if failure == nil {
			continue
		}
		var prior *v1.EpicFailure
		if i > 0 {
			prior = failureIn(versions[i-1].body, id)
		}
		if prior == nil {
			latest = version
			continue
		}
		against := ratingOf(prior)
		if write := newestRatedWrite(id, writes, version.Version); write != nil {
			stored, err := storedRating(write)
			if err != nil {
				return nil, err
			}
			against = stored
		}
		if ratingOf(failure) != against {
			latest = version
		}
	}
	return latest, nil
}

// newestRatedWrite returns the newest write of the F row id that set its rating and was made against a version before
// earlierThan, or nil when none was. Writes are oldest first, so the last one that matches is the newest.
func newestRatedWrite(id string, writes []store.ContractRowWrite, earlierThan int64) *store.ContractRowWrite {
	var newest *store.ContractRowWrite
	for i := range writes {
		write := &writes[i]
		if write.Row == id && write.Rated && write.Version < earlierThan {
			newest = write
		}
	}
	return newest
}

// storedRating returns the rating, verb and response a rating write stored, from the row's value in protobuf JSON.
func storedRating(write *store.ContractRowWrite) (failureRating, error) {
	var failure v1.EpicFailure
	if err := protojson.Unmarshal([]byte(write.Value), &failure); err != nil {
		return failureRating{}, fmt.Errorf("decode value of row write %d: %w", write.Seq, err)
	}
	return ratingOf(&failure), nil
}

// failureIn returns the failure of body whose id is id, or nil when body holds none.
func failureIn(body *v1.EpicContract, id string) *v1.EpicFailure {
	for _, failure := range body.GetFailures() {
		if failure.GetId() == id {
			return failure
		}
	}
	return nil
}

// ratingOf returns the rating, verb and response of failure.
func ratingOf(failure *v1.EpicFailure) failureRating {
	return failureRating{rating: failure.GetRating(), verb: failure.GetVerb(), response: failure.GetResponse()}
}

// ratedByWrite returns the StageFailureRated a write that set its row's rating names.
func ratedByWrite(write *store.ContractRowWrite) *v1.StageFailureRated {
	return &v1.StageFailureRated{
		Row: write.Row, Seq: write.Seq, Version: write.Version,
		Maker: &v1.StageMaker{
			Kind: write.Maker, Quote: write.Quote, Reason: write.MakerReason, Delegation: write.Delegation,
		},
		Writer: write.Session, Words: write.Words, At: write.At,
	}
}

// ratedByVersion returns the StageFailureRated a whole version that rated the row id names: seq 0, no maker, and the
// version's number, writer, words and time.
func ratedByVersion(id string, version *ratedVersion) *v1.StageFailureRated {
	return &v1.StageFailureRated{
		Row: id, Version: version.Version, Writer: version.Writer, Words: version.Words, At: version.At,
	}
}
