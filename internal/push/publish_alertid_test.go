package push

import (
	"net/http"
	"testing"
)

// pubAlertID is a synthetic alert id in the form the engine records it.
const pubAlertID = "synthetic-alert-id"

// pubNamedAndOther returns a publisher whose store holds two subscriptions: other, which accepts every POST, and named,
// which replies with status. It returns both endpoints and the publisher.
func pubNamedAndOther(t *testing.T, status int) (other, named *pubEndpoint, p *Publisher) {
	t.Helper()
	other = newPubEndpoint(t, http.StatusCreated)
	named = newPubEndpoint(t, status)
	p = newPubPublisher(t, named.srv.Client(), other, named)
	subs, err := p.Subscriptions()
	if err != nil {
		t.Fatalf("Subscriptions: %v", err)
	}
	if len(subs) != 2 {
		t.Fatalf("store holds %d subscriptions, want 2", len(subs))
	}
	return other, named, p
}

// assertOnlyNamedPosted checks that err is nil exactly when wantOK holds, that other received no POST and that named
// received exactly one, with the push headers. It returns named's POST.
func assertOnlyNamedPosted(t *testing.T, err error, wantOK bool, other, named *pubEndpoint) pubRequest {
	t.Helper()
	if gotOK := err == nil; gotOK != wantOK {
		t.Errorf("error = %v, want success %v", err, wantOK)
	}
	if got := len(other.received()); got != 0 {
		t.Errorf("other endpoint received %d requests, want none", got)
	}
	req := onePush(t, named)
	assertPushHeaders(t, req)
	return req
}

func TestPublishToOneEndpoint(t *testing.T) {
	t.Parallel()
	outcomes := []struct {
		name   string
		status int
		wantOK bool
	}{
		{name: "created", status: http.StatusCreated, wantOK: true},
		{name: "server error", status: http.StatusInternalServerError},
		{name: "no reply", status: pubHangUp},
	}
	for _, tc := range outcomes {
		t.Run("notification "+tc.name, func(t *testing.T) {
			t.Parallel()
			other, named, p := pubNamedAndOther(t, tc.status)
			n := pubNotification("synthetic question?")

			err := p.PublishTo(t.Context(), named.subscription(), n)
			req := assertOnlyNamedPosted(t, err, tc.wantOK, other, named)
			if got := decryptPush(t, req.body, named.recipient)["question"]; got != n.Question {
				t.Errorf("question = %q, want %q", got, n.Question)
			}
		})
		t.Run("clear "+tc.name, func(t *testing.T) {
			t.Parallel()
			other, named, p := pubNamedAndOther(t, tc.status)
			c := Clear{Host: "synthetic-host", Alert: pubAlertName, Seen: 1700000500}

			err := p.PublishClearTo(t.Context(), named.subscription(), c)
			req := assertOnlyNamedPosted(t, err, tc.wantOK, other, named)
			if got := decryptPush(t, req.body, named.recipient)["kind"]; got != kindClear {
				t.Errorf("kind = %q, want %q", got, kindClear)
			}
		})
	}
}

func TestPayloadCarriesAlertID(t *testing.T) {
	t.Parallel()
	t.Run("notification with id", func(t *testing.T) {
		t.Parallel()
		ep := newPubEndpoint(t, http.StatusOK)
		p := newPubPublisher(t, ep.srv.Client(), ep)
		n := pubNotification("synthetic question?")
		n.ID = pubAlertID

		if err := p.PublishTo(t.Context(), ep.subscription(), n); err != nil {
			t.Fatalf("PublishTo: %v", err)
		}
		payload := decryptPush(t, onePush(t, ep).body, ep.recipient)
		if got, ok := payload["id"]; !ok || got != pubAlertID {
			t.Errorf("id = %q (present %v), want %q", got, ok, pubAlertID)
		}
	})
	t.Run("notification keeps id when summary is shortened", func(t *testing.T) {
		t.Parallel()
		ep := newPubEndpoint(t, http.StatusOK)
		p := newPubPublisher(t, ep.srv.Client(), ep)
		n := pubNotification("synthetic question?")
		n.ID = pubAlertID
		n.Summary = pubEscapedQuestion(3000)

		if err := p.PublishTo(t.Context(), ep.subscription(), n); err != nil {
			t.Fatalf("PublishTo: %v", err)
		}
		req := onePush(t, ep)
		if len(req.body) > pubRecordSize {
			t.Errorf("body is %d bytes, want at most %d", len(req.body), pubRecordSize)
		}
		payload := decryptPush(t, req.body, ep.recipient)
		if got := payload["id"]; got != pubAlertID {
			t.Errorf("id = %q, want %q kept whole", got, pubAlertID)
		}
	})
	t.Run("notification without id", func(t *testing.T) {
		t.Parallel()
		ep := newPubEndpoint(t, http.StatusOK)
		p := newPubPublisher(t, ep.srv.Client(), ep)
		n := pubNotification("synthetic question?")

		if err := p.PublishTo(t.Context(), ep.subscription(), n); err != nil {
			t.Fatalf("PublishTo: %v", err)
		}
		payload := decryptPush(t, onePush(t, ep).body, ep.recipient)
		if value, ok := payload["id"]; ok {
			t.Errorf("payload carries id = %q, want no id key", value)
		}
	})
	t.Run("clear with id", func(t *testing.T) {
		t.Parallel()
		ep := newPubEndpoint(t, http.StatusOK)
		p := newPubPublisher(t, ep.srv.Client(), ep)
		c := Clear{Host: "synthetic-host", Alert: pubAlertName, ID: pubAlertID, Seen: 1700000500}

		if err := p.PublishClearTo(t.Context(), ep.subscription(), c); err != nil {
			t.Fatalf("PublishClearTo: %v", err)
		}
		payload := decryptPush(t, onePush(t, ep).body, ep.recipient)
		if got, ok := payload["id"]; !ok || got != pubAlertID {
			t.Errorf("id = %q (present %v), want %q", got, ok, pubAlertID)
		}
	})
	t.Run("clear without id", func(t *testing.T) {
		t.Parallel()
		ep := newPubEndpoint(t, http.StatusOK)
		p := newPubPublisher(t, ep.srv.Client(), ep)
		c := Clear{Host: "synthetic-host", Alert: pubAlertName, Seen: 1700000500}

		if err := p.PublishClearTo(t.Context(), ep.subscription(), c); err != nil {
			t.Fatalf("PublishClearTo: %v", err)
		}
		payload := decryptPush(t, onePush(t, ep).body, ep.recipient)
		if value, ok := payload["id"]; ok {
			t.Errorf("payload carries id = %q, want no id key", value)
		}
	})
}
