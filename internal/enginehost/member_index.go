package enginehost

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/joshsymonds/orrery/internal/grants"
)

// The preview and fleet board have their own budgets. Keep complete rows
// within the remaining space. References only compress equal display data,
// never matching or selecting requests for the judge.
func memberIndex(offers []grants.MemberOffer) (string, int, error) {
	profiles := make(map[string]int)
	var out strings.Builder
	limit := judgeBodyBytes - judgeBoardBytes - judgePreviewBytes - len(memberInstructions) - judgeLineBytes
	if slices.ContainsFunc(offers, visibleSeries) {
		limit -= len(seriesInstructions)
	}
	for i, o := range offers {
		row := fmt.Sprintf(
			"row %d request=%q since=%s",
			i+1,
			JudgeText(o.RequestID, judgeIDBytes),
			o.Since.UTC().Format(time.RFC3339),
		)
		if o.Deferrals > 0 {
			row += fmt.Sprintf(
				" deferred=%d due=%s last=%q",
				o.Deferrals,
				o.Due.UTC().Format(time.RFC3339),
				JudgeText(o.LastWait, judgeLabelBytes),
			)
		}
		if o.Subscribers > 0 {
			row += fmt.Sprintf(" subscribers=%d oldest=%v", o.Subscribers, o.DemandSince)
		}
		profile, err := visibleProfile(&offers[i], limit-len(row)-len(" \n"))
		if err != nil {
			return "", 0, err
		}
		if ref, ok := profiles[profile]; ok {
			row += fmt.Sprintf(" same details as row %d\n", ref)
		} else {
			profiles[profile] = i + 1
			row += " " + profile + "\n"
		}
		if len(row) > limit {
			delete(profiles, profile)
			// Never accept an approval for a destination hidden from this judge.
			offers[i].Places = nil
			row = fmt.Sprintf(
				"row %d request=%q details too large, wait or deny only\n",
				i+1,
				JudgeText(o.RequestID, judgeIDBytes),
			)
		}
		if out.Len()+len(row) > limit {
			return out.String(), i, nil
		}
		out.WriteString(row)
	}
	return out.String(), len(offers), nil
}

func visibleProfile(offer *grants.MemberOffer, budget int) (string, error) {
	o := *offer
	if !visibleSeries(o) {
		offer.Series = nil
		o.Series = nil
	}
	profile, err := memberProfile(o)
	if len(o.Series) > 0 && (len(profile) > budget || !profileMatches(profile, o.Series)) {
		// The current command can still be judged normally.
		offer.Series = nil
		o.Series = nil
		profile, err = memberProfile(o)
	}
	return profile, err
}

// A masked or clipped plan cannot authorize future argv. Fall back to the
// ordinary offer without ever disclosing a partial declaration.
func visibleSeries(o grants.MemberOffer) bool {
	if o.Kind != grants.KindCommand || len(o.Series) <= 1 || o.LimitSeconds <= 0 {
		return false
	}
	for _, args := range o.Series {
		if len(args) == 0 || !slices.Equal(safeArgv(args), args) || !slices.Equal(maskedCommand(args), args) ||
			judgeSafe(argvText(args)) != argvText(args) {
			return false
		}
		for _, arg := range args {
			if strings.IndexFunc(arg, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
				return false
			}
		}
	}
	return true
}

// Check the final rendered bytes too. Sanitization of the complete profile
// may mask fields that passed the per-argument check.
func profileMatches(profile string, plan [][]string) bool {
	var shown struct {
		Series [][]string `json:"series"`
	}
	return json.Unmarshal([]byte(profile), &shown) == nil &&
		slices.EqualFunc(shown.Series, plan, slices.Equal[[]string])
}

func memberProfile(o grants.MemberOffer) (string, error) {
	o.Program = JudgeText(o.Program, judgeNameBytes)
	o.Workload = JudgeText(o.Workload, judgeLabelBytes)
	o.Project = JudgeText(o.Project, judgeLabelBytes)
	// Row-specific fields are carried separately or private to the broker.
	// Shadow their JSON names without copying the rest of the schema.
	o.Subscribers, o.DemandSince = 0, nil
	var buf strings.Builder
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(struct {
		grants.MemberOffer
		Series  [][]string `json:"series,omitempty"`
		ID      string     `json:"offerId,omitempty"`
		Request string     `json:"requestId,omitempty"`
		Time    string     `json:"since,omitempty"`
	}{MemberOffer: o, Series: o.Series})
	if err != nil {
		return "", fmt.Errorf("encode member offer: %w", err)
	}
	return judgeSafe(strings.TrimSuffix(buf.String(), "\n")), nil
}
