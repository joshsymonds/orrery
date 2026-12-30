package enginehost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"strings"

	"github.com/joshsymonds/vada/internal/delivery/ownerintent"
	"github.com/joshsymonds/vada/internal/store"
)

// moveInstruction runs while holding the session lock. Keep the consumed
// message position through cutover and any superseding private moves.
func (m *Manager) moveInstruction(ctx context.Context, p *store.SessionPlacement, r MoveRequest) error {
	if r.instruction == "" {
		if p.Operation != r.Operation {
			p.RequestDigest = nil
		}
		return nil
	}
	digest := sha256.Sum256([]byte(r.instruction))
	if p.Operation == r.Operation {
		if !bytes.Equal(p.RequestDigest, digest[:]) || r.ExpectedGeneration != p.Generation-1 {
			return errors.New("move request changed; inspect current placement")
		}
		return nil
	}
	db, err := m.placementStore()
	if err != nil {
		return err
	}
	seq, words, err := db.DesignInstruction(ctx, r.ID)
	clause := ownerintent.Directive(words)
	if err != nil || seq <= p.InstructionSeq || len(p.Queue) > 0 ||
		strings.TrimSpace(words) != strings.TrimSpace(r.instruction) ||
		ownerintent.Quoted(words) || ownerintent.Reported(strings.Join(strings.Fields(words), " ")) ||
		strings.Contains(clause, "?") {
		return errors.New("cite the latest unused direct owner message to move this conversation")
	}
	if failure := r.namedDestination(clause); failure != nil {
		return failure
	}
	p.InstructionSeq, p.RequestDigest = seq, digest[:]
	return nil
}

func (r MoveRequest) matchesPlacement(p store.SessionPlacement) bool {
	return r.Host == p.Desired.Host && r.Harness == p.RequestHarness && r.Model == p.RequestModel
}

func (r MoveRequest) namedDestination(words string) error {
	if !ownerintent.Names(words, r.Host) ||
		r.Model != "" && !ownerintent.Names(words, r.Model) ||
		r.Harness != "" && !ownerintent.Names(words, r.Harness) {
		return errors.New("name the destination and any harness or model changes in the owner message")
	}
	return nil
}
