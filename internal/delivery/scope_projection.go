package delivery

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// Only commitments cross the comparison boundary. In particular, Blueprint
// references may include optional test advice and verdicts contain advocacy.
type scopeCommitment struct {
	Subject      string   `json:"subject"`
	Side         string   `json:"side,omitempty"`
	Intent       string   `json:"intent,omitempty"`
	Constraints  string   `json:"constraints,omitempty"`
	Publication  string   `json:"publication,omitempty"`
	Audience     string   `json:"audience,omitempty"`
	Destinations []string `json:"destinations,omitempty"`
	Expected     string   `json:"expected,omitempty"`
}

func designCommitments(a *v1.AgreeRequest, side string) []scopeCommitment {
	rows := make([]scopeCommitment, 1, len(a.Blueprints)+1)
	rows[0] = scopeCommitment{
		Subject: "@design", Side: side, Intent: a.Intent, Constraints: a.Constraints,
		Publication: a.Publication.String(), Audience: a.Audience, Destinations: a.Destinations,
	}
	for _, b := range a.Blueprints {
		// Many adoptions can extend the same Blueprint. Keep examples
		// together where possible and preserve every byte across pages.
		text := b.Expected
		for len(text) > maxClaimBytes {
			end := maxClaimBytes
			if nl := strings.LastIndexByte(text[:end], '\n'); nl >= 0 {
				end = nl + 1
			} else {
				for !utf8.RuneStart(text[end]) {
					end--
				}
			}
			rows = append(rows, scopeCommitment{Subject: b.Id, Side: side, Expected: text[:end]})
			text = text[end:]
		}
		rows = append(rows, scopeCommitment{Subject: b.Id, Side: side, Expected: text})
	}
	return rows
}

func (s *state) scopeProposal(id string) *v1.AgreeRequest {
	for _, h := range s.History {
		if h.OperationId == id && h.Proposal != nil {
			return h.Proposal
		}
	}
	return nil
}

func (s *state) scopeCommitments(i *v1.Invocation) ([]scopeCommitment, error) {
	t := i.ReviewTask
	if t.Draft != "" {
		before := s.scopeProposal(s.deliberation().Proposal)
		if before == nil {
			return nil, stale("original proposal unavailable, return blocked")
		}
		return append(designCommitments(before, "before"), designCommitments(s.Draft, "after")...), nil
	}

	// A recovery may retain earlier investigations. Only the latest
	// Materiality and its Assessment supply this wave's obligations.
	expected := make(map[string]string, len(t.Claims))
	for _, id := range slices.Backward(s.reviewFor(i).Assignments) {
		task := s.invocation(id).GetReviewTask()
		if task.GetStage() != materiality && task.GetStage() != assessment {
			continue
		}
		for _, v := range task.Verdicts {
			if v.Result == correctClaim && v.SameAs == "" {
				expected[v.Finding] = v.Expected
			}
		}
		if task.Stage == materiality {
			break
		}
	}

	rows := make([]scopeCommitment, len(t.Claims))
	for n, id := range t.Claims {
		if !boundedText(expected[id]) {
			return nil, stale("missing observable obligation, return blocked")
		}
		rows[n] = scopeCommitment{Subject: strconv.Itoa(n + 1), Expected: expected[id]}
	}
	return rows, nil
}

const (
	comparisonPart = "comparison"
	filesPart      = "files"
	patchPart      = "patch"
)

func scopeRead(t *v1.ReviewTask, part string) error {
	if t.Sealed != 0 {
		return denied("Review closed")
	}
	if t.Expectations == "" {
		return denied("record independent expectations before inspecting the comparison")
	}
	switch part {
	case comparisonPart:
		return nil
	case sourcePart, searchPart, filesPart, patchPart:
		if t.Draft == "" {
			return nil
		}
	}
	return denied("inspect only the assigned comparison and any permitted Candidate source")
}

func (s *state) scopeComparison(i *v1.Invocation, req *v1.InspectRequest, out *v1.InspectResponse) error {
	rows, err := s.scopeCommitments(i)
	if err != nil {
		return err
	}
	if req.Id != "" || req.Cursor < 0 || req.Cursor != 0 && req.Cursor >= int64(len(rows)) {
		return invalid("inspect comparison without id and use only the returned cursor")
	}
	// Keep each row intact, including across a page boundary within a Blueprint.
	const pageBytes = 16 << 10
	var page strings.Builder
	page.WriteByte('[')
	for n := req.Cursor; n < int64(len(rows)); n++ {
		row, failure := json.Marshal(rows[n])
		if failure != nil {
			return fmt.Errorf("encode comparison: %w", failure)
		}
		if n > req.Cursor {
			if page.Len()+len(row)+2 > pageBytes {
				out.Cursor = n
				break
			}
			page.WriteByte(',')
		}
		page.Write(row)
	}
	page.WriteByte(']')
	out.Diff = page.String()
	return nil
}

func (s *state) scopeAction(i *v1.Invocation, m *v1.ActRequest) error {
	t := i.ReviewTask
	switch a := m.Action.(type) {
	case *v1.ActRequest_Expectations:
		if t.Expectations != "" {
			return stale("expectations already recorded, inspect comparison")
		}
		if !boundedText(a.Expectations) {
			return invalid("give independent expectations within 2048 bytes")
		}
		t.Expectations = capture.Summary(a.Expectations)
	case *v1.ActRequest_ScopeReport:
		if t.Expectations == "" {
			return denied("record independent expectations first")
		}
		if t.ScopeReport != nil {
			return stale("scope report already recorded")
		}
		rows, err := s.scopeCommitments(i)
		if err != nil {
			return err
		}
		report := proto.CloneOf(a.ScopeReport)
		if failure := validateScopeReport(report, rows); failure != nil {
			return failure
		}
		t.ScopeReport = report
	default:
		return denied("record only expectations and one scopeReport")
	}
	return nil
}

func validateScopeReport(report *v1.ScopeReport, rows []scopeCommitment) error {
	if report == nil {
		return invalid("give a scopeReport with concerns, possibly empty")
	}
	allowed := make(map[string]bool, len(rows))
	for _, row := range rows {
		allowed[row.Subject] = true
	}
	for _, concern := range report.Concerns {
		if len(concern.GetSubjects()) == 0 || !boundedText(concern.Basis) || !boundedText(concern.Counterexample) {
			return invalid("give subjects, basis and counterexample for each concern, within 2048 bytes per text")
		}
		seen := make(map[string]bool, len(concern.Subjects))
		for _, id := range concern.Subjects {
			if !allowed[id] || seen[id] {
				return invalid("use distinct subjects from the comparison for each concern")
			}
			seen[id] = true
		}
		concern.Basis = capture.Summary(concern.Basis)
		concern.Counterexample = capture.Summary(concern.Counterexample)
	}
	return nil
}
