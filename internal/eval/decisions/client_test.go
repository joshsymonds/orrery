package decisions

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type transport func(*http.Request) (*http.Response, error)

func (fn transport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func synthetic(t *testing.T, rt transport) *Client {
	t.Helper()
	c, err := NewClient("synthetic-secret", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = rt
	return c
}

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func sample() Request {
	return Request{Model: "example/judge-1.2", State: "two toy claims", Questions: map[string]Question{
		"same":  {Type: "noul", Instructions: "Same cause?"},
		"clear": {Type: "noul", Instructions: "Enough evidence?"},
	}}
}

const good = `{"id":"abc","model":"example/judge-1.2","answers":{"same":{"noul":0},"clear":{"noul":1}},"usage":{"cost":0.0007,"input_tokens":30,"output_tokens":2}}`

func TestDecide(t *testing.T) {
	c := synthetic(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://openrouter.ai/api/v1/decisions" || r.Method != http.MethodPost ||
			r.Header.Get("Authorization") != "Bearer synthetic-secret" ||
			r.Header.Get("Content-Type") != "application/json" {
			t.Fatal("unexpected request")
		}
		data, err := io.ReadAll(r.Body)
		const want = `{"model":"example/judge-1.2","state":"two toy claims","questions":{"clear":{"type":"noul","instructions":"Enough evidence?"},"same":{"type":"noul","instructions":"Same cause?"}}}`
		if err != nil || string(data) != want {
			t.Fatalf("wrong payload: %s", data)
		}
		return response(200, strings.Replace(good, "{", `{"latency_ms":-1,`, 1)), nil
	})
	res, err := c.Decide(t.Context(), sample())
	if err != nil || res.ID != "abc" || res.LatencyMS < 0 || *res.Usage.Cost != 0.0007 ||
		*res.Usage.InputTokens != 30 || *res.Usage.OutputTokens != 2 || *res.Answers["same"].Noul != 0 || *res.Answers["clear"].Noul != 1 {
		t.Fatalf("result %+v, error %v", res, err)
	}
}

func TestRejectResponses(t *testing.T) {
	for _, body := range []string{
		"synthetic-secret", good + good, good + strings.Repeat(" ", maxResponseBytes),
		strings.Replace(good, "example", "other", 1),
		strings.Replace(good, `"id"`, `"unexpected"`, 1),
		strings.Replace(good, `"same"`, `"missing"`, 1),
		strings.Replace(good, `"same":`, `"extra":{"noul":0},"same":`, 1),
		strings.Replace(good, `"noul":0`, `"noul":null`, 1),
		strings.Replace(good, `"noul":0`, `"noul":-0.01`, 1),
		strings.Replace(good, `"noul":0`, `"noul":1.001`, 1),
		strings.Replace(good, `"noul":0`, `"noul":"0.5"`, 1),
		strings.Replace(good, `"cost"`, `"list_price"`, 1),
		strings.Replace(good, "0.0007", "-1", 1),
		strings.Replace(good, "30", "-1", 1),
	} {
		c := synthetic(t, func(*http.Request) (*http.Response, error) { return response(200, body), nil })
		res, err := c.Decide(t.Context(), sample())
		if err == nil || res.Answers != nil || strings.Contains(err.Error(), "synthetic-secret") {
			t.Fatalf("invalid response accepted or leaked: %.160s", body)
		}
		if strings.Contains(body, "other/") && (res.Usage.Cost == nil || *res.Usage.Cost != 0.0007) {
			t.Error("lost charge for mismatched model")
		}
	}
}

func TestNoRedirectOrErrorLeak(t *testing.T) {
	for _, status := range []int{0, 307, 429} {
		calls := 0
		c := synthetic(t, func(*http.Request) (*http.Response, error) {
			calls++
			if status == 0 {
				return nil, errors.New("synthetic-secret")
			}
			r := response(status, "synthetic-secret")
			r.Header.Set("Location", "https://example.invalid/synthetic-secret")
			return r, nil
		})
		_, err := c.Decide(t.Context(), sample())
		if calls != 1 || err == nil || strings.Contains(err.Error(), "synthetic-secret") {
			t.Fatalf("calls %d, error %v", calls, err)
		}
	}
}

func TestGuards(t *testing.T) {
	for _, model := range []string{"", "auto", "openrouter/auto", "openrouter/free", "example/AUTO", "x/y-latest", "x/y:online", "x/*"} {
		if ValidateModel(model) == nil {
			t.Errorf("accepted %q", model)
		}
	}
	if _, err := NewClient("", time.Second); err == nil {
		t.Error("empty key")
	}
	if _, err := NewClient("synthetic", 0); err == nil {
		t.Error("unbounded timeout")
	}
	for _, state := range []string{" ", "\xff", strings.Repeat("é", MaxStateBytes/2+1)} {
		if ValidateInput(state, sample().Questions) == nil {
			t.Error("accepted invalid state")
		}
	}
	for _, qs := range []map[string]Question{nil, {"same": {Type: "text", Instructions: "?"}}, {"same": {Type: "noul", Instructions: strings.Repeat("x", 2049)}}} {
		if ValidateInput("x", qs) == nil {
			t.Error("accepted invalid questions")
		}
	}
	if _, err := NewClient("synthetic\nheader", time.Second); err == nil {
		t.Error("accepted multiline key")
	}
	if _, err := NewClient("synthetic", 6*time.Minute); err == nil {
		t.Error("accepted excessive timeout")
	}
}

func TestTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := synthetic(t, func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		res, err := c.Decide(t.Context(), sample())
		if !errors.Is(err, context.DeadlineExceeded) || res.LatencyMS != 1000 {
			t.Fatalf("elapsed %d ms, error %v", res.LatencyMS, err)
		}
	})
}

func TestInvalidRequestNeverSent(t *testing.T) {
	c := synthetic(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("dispatched invalid input")
		return nil, errors.New("unexpected dispatch")
	})
	req := sample()
	req.Questions["bad name"] = Question{Type: "noul", Instructions: "?"}
	if _, err := c.Decide(t.Context(), req); err == nil {
		t.Fatal("accepted invalid question key")
	}
	req = sample()
	req.Model = "example/judge-latest"
	if _, err := c.Decide(t.Context(), req); err == nil {
		t.Fatal("accepted floating model")
	}
}

func TestMalformedProbabilityPreservesMeasuredCharge(t *testing.T) {
	c := synthetic(t, func(*http.Request) (*http.Response, error) {
		return response(http.StatusOK, strings.Replace(good, `"noul":1`, `"noul":"private"`, 1)), nil
	})
	got, err := c.Decide(t.Context(), sample())
	if err == nil || strings.Contains(err.Error(), "private") || got.Answers != nil ||
		got.Usage.Cost == nil || *got.Usage.Cost != .0007 {
		t.Fatalf("got %+v, error %v", got, err)
	}
}

func TestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := synthetic(t, func(r *http.Request) (*http.Response, error) {
		cancel()
		return nil, r.Context().Err()
	})
	if _, err := c.Decide(ctx, sample()); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost caller cancellation: %v", err)
	}
}

func TestUninitializedClient(t *testing.T) {
	var c Client
	if _, err := c.Decide(t.Context(), sample()); err == nil {
		t.Fatal("accepted uninitialized client")
	}
}
