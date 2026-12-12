package stage

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// answeredHeading heads the section of a steelman packet that gives the tested contract's answered decisions.
const answeredHeading = "## Decisions already answered"

// noAnswerRecord is what a packet says of an answer that neither the design's log nor a row write records the giving
// of: it was stored with the contract's text, by a proposal, a revision or a draft.
const noAnswerRecord = "no record names who gave this answer, which was stored with the contract's text"

// ownerAnswerer is how a packet names the owner as the one who gave an answer.
const ownerAnswerer = "the owner"

// answerRecord is one record of who gave a decision its answer: at is when, in unix seconds, and who names them.
type answerRecord struct {
	at  int64
	who string
}

// answeredText returns the section of a steelman packet that gives each decision of contract that has an answer, in the
// contract's order: its id, question and options, the row it concerns when it names one, its answer, and who gave the
// answer, as the log of design and the contract's row writes record it (answerRecords). A pass reads there what the
// owner has already decided. It is "" when no decision has an answer, and then neither record is read.
func (s *Service) answeredText(
	ctx context.Context, design, contract string, decisions []store.ContractDecision,
) (string, error) {
	answered := slices.DeleteFunc(slices.Clone(decisions), func(decision store.ContractDecision) bool {
		return decision.Answer == ""
	})
	if len(answered) == 0 {
		return "", nil
	}
	lines, err := s.cfg.Store.DesignLog(ctx, design)
	if err != nil {
		return "", fmt.Errorf("read log of design %s: %w", design, err)
	}
	writes, err := s.cfg.Store.ContractRowWrites(ctx, contract)
	if err != nil {
		return "", fmt.Errorf("read row writes of %s: %w", contract, err)
	}
	var doc strings.Builder
	doc.WriteString(answeredHeading + "\n\n")
	for _, decision := range answered {
		records, recordsErr := answerRecords(contract, decision, lines, writes)
		if recordsErr != nil {
			return "", recordsErr
		}
		fmt.Fprintf(&doc, "- %s\n  Answer: %s\n  Answered by: %s\n",
			answeredDecisionText(decision), oneLine(decision.Answer), answeredBy(records))
	}
	return doc.String(), nil
}

// answeredDecisionText is an answered decision's id and question, with its options when it has any and the row it
// concerns when it names one.
func answeredDecisionText(decision store.ContractDecision) string {
	text := decision.ID + " " + oneLine(decision.Question)
	if len(decision.Options) > 0 {
		text += " Options: " + oneLine(strings.Join(decision.Options, ", "))
	}
	if decision.Row != "" {
		text += " (concerns " + decision.Row + ")"
	}
	return text
}

// answeredBy names who gave an answer, from its records, oldest first: the first, then each later one after "then". An
// answer with no record says so (noAnswerRecord).
func answeredBy(records []answerRecord) string {
	if len(records) == 0 {
		return noAnswerRecord
	}
	names := make([]string, 0, len(records))
	for _, record := range records {
		names = append(names, record.who)
	}
	return strings.Join(names, "; then ")
}

// answerRecords returns the records of who gave decision of contract the answer it holds, oldest first. A record is a
// line of the design's log that an answer to the decision logged, which names the contract and the decision, or a write
// of the decision's row whose value holds the answer. A write that holds another answer, or none, is not one, and
// neither is a removal. A row write whose value does not decode is an error.
func answerRecords(
	contract string, decision store.ContractDecision, lines []store.DesignLogLine, writes []store.ContractRowWrite,
) ([]answerRecord, error) {
	var records []answerRecord
	for _, line := range lines {
		if line.What == answeredWhat && slices.Equal(line.IDs, []string{contract, decision.ID}) {
			records = append(records, answerRecord{at: line.At, who: logAnswerer(line)})
		}
	}
	for _, write := range writes {
		if write.Row != decision.ID || write.Action != store.RowActionWrite || write.Value == "" {
			continue
		}
		var written v1.ContractDecision
		if err := protojson.Unmarshal([]byte(write.Value), &written); err != nil {
			return nil, fmt.Errorf("decode write %d of row %s of %s: %w", write.Seq, write.Row, contract, err)
		}
		if written.GetAnswer() == decision.Answer {
			records = append(records, answerRecord{at: write.At, who: rowAnswerer(write)})
		}
	}
	slices.SortStableFunc(records, func(a, b answerRecord) int { return cmp.Compare(a.at, b.at) })
	return records, nil
}

// logAnswerer names who a line of the design's log says gave an answer: the owner, or the conversation deciding for the
// owner, with the reason it gave, which is the line's words.
func logAnswerer(line store.DesignLogLine) string {
	if line.Maker == store.LogMakerOwner {
		return ownerAnswerer
	}
	return "the conversation, deciding for the owner: " + oneLine(line.Words)
}

// rowAnswerer names who a row write says wrote it, by its maker: the owner, with the words the conversation quotes
// when it quotes any; the conversation deciding for the owner, with its reason and the delegation it rests on when it
// names one; or, for a write that names no maker, the owner when no session made it and otherwise the conversation on
// its own account.
func rowAnswerer(write store.ContractRowWrite) string {
	switch write.Maker {
	case store.StageMakerOwnerServe:
		return ownerAnswerer
	case store.StageMakerOwnerConversation:
		return fmt.Sprintf("%s, whose words the conversation quotes: %q", ownerAnswerer, oneLine(write.Quote))
	case store.StageMakerConversation:
		who := "the conversation, deciding for the owner: " + oneLine(write.MakerReason)
		if write.Delegation != "" {
			who += " (delegation: " + oneLine(write.Delegation) + ")"
		}
		return who
	}
	if write.Session == "" {
		return ownerAnswerer
	}
	return "the conversation, on its own account"
}

// oneLine returns text with every run of whitespace, newlines included, made a single space.
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
