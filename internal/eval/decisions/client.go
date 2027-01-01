// Package decisions submits bounded, explicit propositions to OpenRouter.
package decisions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	endpoint = "https://openrouter.ai/api/v1/decisions"
	// MaxStateBytes limits the UTF-8 evidence sent in a single request.
	MaxStateBytes    = 32 << 10
	maxResponseBytes = 256 << 10
)

// Request contains only the pinned judge, visible evidence and questions.
type Request struct {
	Model     string              `json:"model"`
	State     string              `json:"state"`
	Questions map[string]Question `json:"questions"`
}

// Question describes a binary proposition using the Decisions noul type.
type Question struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
}

var (
	modelID    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*/[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
	questionID = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)
)

// ValidateModel checks provider/model syntax and rejects known floating aliases.
func ValidateModel(model string) error {
	lower := strings.ToLower(model)
	if len(model) > 160 || !modelID.MatchString(model) || strings.HasSuffix(lower, "/auto") ||
		lower == "openrouter/free" || strings.HasSuffix(lower, "latest") {
		return errors.New("specify a pinned provider/model")
	}
	return nil
}

// Validate checks the model and bounded inputs before dispatch.
func (r Request) Validate() error {
	if err := ValidateModel(r.Model); err != nil {
		return err
	}
	return ValidateInput(r.State, r.Questions)
}

// ValidateInput checks evidence size and the names, types and instructions of all questions.
func ValidateInput(state string, questions map[string]Question) error {
	if len(state) > MaxStateBytes || !utf8.ValidString(state) || strings.TrimSpace(state) == "" {
		return errors.New("invalid or oversized state")
	}
	if len(questions) < 1 || len(questions) > 8 {
		return errors.New("expected 1 to 8 questions")
	}
	for name, q := range questions {
		if !questionID.MatchString(name) || q.Type != "noul" || len(q.Instructions) > 2048 ||
			!utf8.ValidString(q.Instructions) || strings.TrimSpace(q.Instructions) == "" {
			return errors.New("invalid question name, type or instructions")
		}
	}
	return nil
}

// Answer holds a probability, with nil indicating a missing value.
type Answer struct {
	Noul *float64 `json:"noul"`
}

// Usage records the routed charge and optional provider token counts.
//
//nolint:tagliatelle // OpenRouter uses snake_case for token counts.
type Usage struct {
	Cost         *float64 `json:"cost"` // USD, nil when unknown
	InputTokens  *int64   `json:"input_tokens"`
	OutputTokens *int64   `json:"output_tokens"`
}

// Result combines a Decisions response with elapsed time measured locally.
type Result struct {
	ID        string            `json:"id"`
	Model     string            `json:"model"`
	Answers   map[string]Answer `json:"answers"`
	Usage     Usage             `json:"usage"`
	LatencyMS int64             `json:"latency_ms"` //nolint:tagliatelle // Stable ledger field.
}

// Validate requires a known finite charge and nonnegative counts when present.
func (u Usage) Validate() error {
	if u.Cost == nil || *u.Cost < 0 || math.IsNaN(*u.Cost) || math.IsInf(*u.Cost, 0) {
		return errors.New("missing or invalid usage.cost")
	}
	if (u.InputTokens != nil && *u.InputTokens < 0) || (u.OutputTokens != nil && *u.OutputTokens < 0) {
		return errors.New("negative token count")
	}
	return nil
}

// Validate checks both live responses and locally replayed results.
func (r Result) Validate(req Request) error {
	if err := r.Usage.Validate(); err != nil {
		return err
	}
	if r.Model != req.Model || strings.TrimSpace(r.ID) == "" || len(r.ID) > 512 || r.LatencyMS < 0 {
		return errors.New("unexpected response model or invalid response metadata")
	}
	if len(r.Answers) != len(req.Questions) {
		return errors.New("wrong number of answers")
	}
	for name := range req.Questions {
		p := r.Answers[name].Noul
		if p == nil || math.IsNaN(*p) || *p < 0 || *p > 1 {
			return errors.New("missing or invalid probability")
		}
	}
	return nil
}

// Client submits Decisions requests with a bounded timeout and no redirects.
type Client struct {
	key  string
	http *http.Client
}

// NewClient configures a client for the fixed OpenRouter Decisions endpoint.
func NewClient(key string, timeout time.Duration) (*Client, error) {
	if strings.TrimSpace(key) == "" || strings.ContainsAny(key, "\r\n") {
		return nil, errors.New("missing or invalid OpenRouter key")
	}
	if timeout <= 0 || timeout > 5*time.Minute {
		return nil, errors.New("timeout must be positive and at most 5m")
	}
	return &Client{key: key, http: &http.Client{
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Decide makes one POST without application retries. On error only elapsed
// time and valid usage, if available, are returned. Never echo provider text.
func (c *Client) Decide(ctx context.Context, req Request) (result Result, err error) {
	if c == nil || c.http == nil {
		return Result{}, errors.New("uninitialized Decisions client")
	}
	if validationErr := req.Validate(); validationErr != nil {
		return Result{}, validationErr
	}
	body, err := json.Marshal(req)
	if err != nil {
		return Result{}, errors.New("cannot encode request")
	}
	post, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Result{}, errors.New("cannot create request")
	}
	post.Header.Set("Authorization", "Bearer "+c.key)
	post.Header.Set("Content-Type", "application/json")
	start := time.Now()
	defer func() { result.LatencyMS = time.Since(start).Milliseconds() }()
	resp, err := c.http.Do(post)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return Result{}, context.Canceled
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return Result{}, context.DeadlineExceeded
		}
		return Result{}, errors.New("decision request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("decision HTTP status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil || len(data) > maxResponseBytes {
		return Result{}, errors.New("unreadable or oversized decision response")
	}
	return decodeResult(data, req)
}

func decodeResult(data []byte, req Request) (Result, error) {
	var decoded Result
	var err error
	if json.Unmarshal(data, &decoded) != nil {
		err = errors.New("invalid decision JSON")
	} else {
		decoded.LatencyMS = 0 // only trust the local clock
		err = decoded.Validate(req)
	}
	if err == nil {
		return decoded, nil
	}
	// A malformed answer can still incur a measured charge. Decode usage
	// independently instead of relying on a partially decoded response.
	var billing struct {
		Usage Usage `json:"usage"`
	}
	if json.Unmarshal(data, &billing) == nil && billing.Usage.Validate() == nil {
		return Result{Usage: billing.Usage}, err
	}
	return Result{}, err
}
