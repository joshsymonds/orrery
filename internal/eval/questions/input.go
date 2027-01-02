package questions

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"

	"github.com/joshsymonds/vada/internal/eval/decisions"
	"github.com/joshsymonds/vada/internal/eval/judge"
	"github.com/joshsymonds/vada/internal/redact"
)

type input struct {
	ID, Cluster, Split, Criterion, Version string
	Label                                  jsontext.Value // Distinguish an explicit null from a missing key.
	State                                  string
}

func readBatch(ctx context.Context, in io.Reader, model string, limit int) ([]packet, error) {
	// Hold the validated snapshot in memory so that a changing input cannot
	// substitute new evidence after validation.
	const maxInput = 64 << 20
	r := &io.LimitedReader{R: in, N: maxInput + 1}
	scanner := bufio.NewScanner(r)
	// Allow even fully Unicode-escaped evidence plus the envelope.
	const maxLine = 256 << 10
	scanner.Buffer(nil, maxLine)
	var batch []packet
	ids := make(map[string]bool)
	splits := make(map[string]string)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("questions: %w", err)
		}
		if limit > 0 && len(batch) >= limit {
			return nil, errors.New("batch exceeds --max-questions")
		}
		p, err := decode(scanner.Bytes(), model)
		if err != nil {
			return nil, fmt.Errorf("question %d: %w", len(batch)+1, err)
		}
		o := p.record
		if ids[o.ID] {
			return nil, fmt.Errorf("question %d: repeated ID", len(batch)+1)
		}
		if split := splits[o.Cluster]; split != "" && split != o.Split {
			return nil, fmt.Errorf("question %d: cluster crosses splits", len(batch)+1)
		}
		ids[o.ID], splits[o.Cluster] = true, o.Split
		batch = append(batch, p)
	}
	if scanner.Err() != nil || r.N == 0 {
		return nil, fmt.Errorf("question %d: unreadable or oversized input", len(batch)+1)
	}
	if len(batch) == 0 {
		return nil, errors.New("empty question batch")
	}
	if err := checkBatch(batch, ids, splits); err != nil {
		return nil, err
	}
	return batch, nil
}

// Each cluster already has a single split. Check exact repeats and scan
// evidence against all batch keys, including those from later rows.
func checkBatch(batch []packet, ids map[string]bool, splits map[string]string) error {
	type evidence struct{ state, criterion, version string }
	clusters := make(map[evidence]string)
	for i, p := range batch {
		o := p.record
		key := evidence{p.request.State, o.Criterion, o.Version}
		if cluster := clusters[key]; cluster != "" && cluster != o.Cluster {
			return fmt.Errorf("question %d: identical evidence for this proposition crosses clusters", i+1)
		}
		clusters[key] = o.Cluster
		if err := checkEvidence(p, ids, splits); err != nil {
			return fmt.Errorf("question %d: %w", i+1, err)
		}
	}
	return nil
}

func checkEvidence(p packet, ids map[string]bool, splits map[string]string) error {
	texts := []string{p.request.State}
	if p.record.Criterion == sameIssue {
		fields, err := judge.SameIssueFields(p.request.State)
		if err != nil {
			return fmt.Errorf("campaign evidence: %w", err)
		}
		// Escapes such as \n can hide token boundaries inside the JSON string.
		texts = append(texts, fields...)
	}
	for _, text := range texts {
		if strings.ContainsFunc(text, hidden) || unsafeState.MatchString(text) || redact.SignalText(text) != text {
			return errors.New("unsafe or unblinded state")
		}
		if containsIdentity(text, ids, splits) {
			return errors.New("batch identity in state")
		}
	}
	return nil
}

func containsIdentity(state string, ids map[string]bool, splits map[string]string) bool {
	for _, word := range token.FindAllString(state, -1) {
		if ids[word] || splits[word] != "" {
			return true
		}
		word = strings.TrimRight(word, ".")
		if ids[word] || splits[word] != "" {
			return true
		}
	}
	return false
}

func decode(line []byte, model string) (packet, error) {
	var row input
	var label *bool
	if json.Unmarshal(line, &row, json.RejectUnknownMembers(true)) != nil || json.Unmarshal(row.Label, &label) != nil {
		return packet{}, errors.New("invalid question JSON or missing Label")
	}
	if !validKey(row.ID) || !validKey(row.Cluster) {
		return packet{}, errors.New("invalid ID or Cluster")
	}
	if row.Split != "development" && row.Split != "calibration" && row.Split != "holdout" {
		return packet{}, errors.New("invalid split")
	}
	name, q, ok := proposition(row.Criterion, row.Version)
	if !ok {
		return packet{}, errors.New("unknown criterion or version")
	}
	req := decisions.Request{
		Model: model, State: row.State,
		Questions: map[string]decisions.Question{name: q},
	}
	if err := req.Validate(); err != nil {
		return packet{}, fmt.Errorf("invalid question: %w", err)
	}
	return packet{
		record: observation{
			ID:        row.ID,
			Cluster:   row.Cluster,
			Split:     row.Split,
			Model:     model,
			Criterion: row.Criterion,
			Version:   row.Version,
			Label:     label,
		},
		request: req,
		name:    name,
	}, nil
}

func validKey(key string) bool {
	return opaque.MatchString(key) && !unsafeState.MatchString(key) && redact.Text(key) == key
}

func hidden(r rune) bool {
	return (unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r') || unicode.Is(unicode.Cf, r)
}

// Reject obvious disclosure markers. Free text still requires human review.
// Silently rewriting evidence would change the proposition being calibrated.
var (
	opaque      = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	token       = regexp.MustCompile(`[a-zA-Z0-9][a-zA-Z0-9_.-]*`)
	unsafeState = regexp.MustCompile(`(?i)(?:` +
		`\b(?:(?:candidate|reviewer|judge|author|reference|expected|correct|gold|session|routed)[ _-]?)?` +
		`(?:id|cluster|split|label|gold|verdict|answer(?:[ _-]?key)?|ground[ _-]?truth|probability|` +
		`model(?:[ _-]?(?:id|identity|name))?|harness|agent|author|judge|price|cost|usd|api[ _-]?key|` +
		`candidate|reviewer|provider)["']?\s*(?:[:=]|is\b)|` +
		`\b(?:written|authored|submitted|reviewed|generated) by\b|` +
		`\b(?:openai|anthropic|openrouter|google|mistralai)/|\b(?:gpt|claude|gemini)-[a-z0-9]|` +
		`\b(?:sk-|gh[pousr]_|github_pat_|xox[a-z]-|openrouter_api_key\b)|` +
		`://|@|/(?:home|users|root|private)/|~[/\\]|[a-z]:\\|\$[0-9])`)
)
