package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
)

// quoteHost is the synthetic launcher boundary. The reader under test is real;
// only the replies are supplied. It records every argv and counts launches, so
// a quote that mutated anything would show up as an unexpected call.
type quoteHost struct {
	hostexec.Host
	t        *testing.T
	sample   spotSample
	offer    []byte
	readErr  error
	onOffer  func()
	calls    [][]string
	launches int
}

func (h *quoteHost) Command(ctx context.Context, c hostexec.CommandCall) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h.calls = append(h.calls, c.Argv)
	switch {
	case slices.Equal(c.Argv, []string{"bash", "-c", describeSpot, "spot-observe", quoteClass().Name}):
		return json.Marshal(h.sample)
	case slices.Equal(c.Argv, quoteArgv(quoteClass().Name, quotePrimary())) ||
		slices.Equal(c.Argv, quoteArgv(quoteClass().Name, quoteFallback())):
		if h.onOffer != nil {
			h.onOffer()
		}
		if h.readErr != nil {
			return nil, h.readErr
		}
		return h.offer, nil
	}
	h.t.Errorf("unexpected command %v", c.Argv)
	return nil, errors.New("unexpected command")
}

func (h *quoteHost) Launch(context.Context, hostexec.Launch) (hostexec.Held, error) {
	h.launches++
	h.t.Error("quote launched an instance")
	return nil, errors.New("launch refused")
}

func quotePrimary() SpotOffering {
	return SpotOffering{InstanceType: "m8a.large", Region: "us-west-2", Zone: "us-west-2a"}
}

func quoteFallback() SpotOffering {
	return SpotOffering{InstanceType: "m8a.xlarge", Region: "us-west-2", Zone: "us-west-2a"}
}

func quoteClass() hosts.Class {
	return hosts.Class{
		Name:     "gates",
		Launcher: "launcher-host",
		Launch:   []string{"adapter", "launch", "gates"},
		Retire:   []string{"adapter", "retire"},
		List:     []string{"adapter", "list", "gates"},
	}
}

// quoteRig holds one approved selection, one synthetic launcher and a clock
// the test may advance between the occupancy read and the offering read.
type quoteRig struct {
	t     *testing.T
	sel   ExerciseSelection
	host  *quoteHost
	clock time.Time
	auth  spotAuthority
}

func newQuoteRig(t *testing.T) *quoteRig {
	t.Helper()
	sel, err := approveExerciseSelection(ExerciseSelection{
		ProgramSHA256:  "program-digest",
		AliasKeySHA256: "alias-digest",
		Releases:       []string{"release-a"},
		Workloads: []WorkloadSelector{
			{WorkloadID: "workload-1", Producers: []v1.ProofSource{v1.ProofSource_PROOF_SOURCE_PROVIDER}},
		},
		Scope:    ExerciseScope{ExerciseID: "exercise-1"},
		Limits:   DisposableLimits{MaxInstances: 1, MaxHourlyUSD: 0.10},
		Launcher: LauncherPrivate,
		Placement: PlacementSelection{
			InstanceTypes: []string{quotePrimary().InstanceType, quoteFallback().InstanceType},
			Regions:       []string{"us-west-2"},
			Zones:         []string{"us-west-2a"},
		},
		Provenance: DeploymentProvenance{Generation: 4, Commit: "commit-4", DescriptorSHA256: "descriptor-4"},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := &quoteRig{t: t, sel: sel, clock: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	r.host = &quoteHost{t: t, sample: spotSample{Limit: "5", Spent: "2", Boxes: []spotBox{}}}
	r.auth = spotAuthority{
		Host:       r.host,
		Now:        func() time.Time { return r.clock },
		spotSource: spotSource{Class: quoteClass(), MaxAge: time.Minute},
		budget:     5,
	}
	r.offer(quotePrimary(), func(*spotOfferingReply) {})
	return r
}

// offer sets the synthetic offering reply to a valid baseline for want, then
// applies the case's mutation.
func (r *quoteRig) offer(want SpotOffering, mutate func(*spotOfferingReply)) {
	reply := spotOfferingReply{
		Class:        quoteClass().Name,
		InstanceType: want.InstanceType,
		Region:       want.Region,
		Zone:         want.Zone,
		Offerings:    1,
		PriceAt:      "2026-12-15T09:59:00Z",
		Prices:       []string{"0.0420"},
	}
	mutate(&reply)
	data, err := json.Marshal(reply)
	if err != nil {
		r.t.Fatal(err)
	}
	r.host.offer = data
}

func (r *quoteRig) quote(want SpotOffering) (SpotQuote, error) {
	return r.auth.Quote(r.t.Context(), &r.sel, want)
}

// requireReadOnly checks the exact requests made, in order, and that nothing
// was launched, retired or bought.
func (r *quoteRig) requireReadOnly(want SpotOffering, calls int) {
	r.t.Helper()
	if r.host.launches != 0 || len(r.host.calls) != calls {
		r.t.Fatalf("launches=%d calls=%v", r.host.launches, r.host.calls)
	}
	expected := [][]string{
		{"bash", "-c", describeSpot, "spot-observe", quoteClass().Name},
		quoteArgv(quoteClass().Name, want),
	}
	for i, argv := range r.host.calls {
		if !slices.Equal(argv, expected[i]) {
			r.t.Fatalf("call %d = %v, want %v", i, argv, expected[i])
		}
	}
}

func requireRefused(t *testing.T, err error, reason string) {
	t.Helper()
	if !errors.Is(err, errOfferingRefused) || !strings.Contains(err.Error(), reason) {
		t.Fatalf("err = %v, want refusal %q", err, reason)
	}
}

func TestFleetR12_ExerciseQuote(t *testing.T) {
	t.Run("vacant", func(t *testing.T) {
		r := newQuoteRig(t)
		quote, err := r.quote(quotePrimary())
		if err != nil {
			t.Fatal(err)
		}
		if quote.HourlyUSD != 0.042 || quote.Offering != quotePrimary() || quote.Class != "gates" {
			t.Fatalf("quote = %+v", quote)
		}
		if quote.Provenance != r.sel.Provenance || quote.Seal == "" || quote.Evidence == nil ||
			!quote.PriceAt.Equal(time.Date(2026, 12, 15, 9, 59, 0, 0, time.UTC)) {
			t.Fatalf("provenance, seal, evidence or price time missing: %+v", quote)
		}
		if !quote.Freshness.Authenticated || !quote.Freshness.ValidUntil.Equal(r.clock.Add(time.Minute)) {
			t.Fatalf("freshness = %+v", quote.Freshness)
		}
		r.requireReadOnly(quotePrimary(), 2)
	})

	t.Run("authorized-fallback", func(t *testing.T) {
		r := newQuoteRig(t)
		r.offer(quoteFallback(), func(reply *spotOfferingReply) { reply.Prices = []string{"0.0610"} })
		quote, err := r.quote(quoteFallback())
		if err != nil {
			t.Fatal(err)
		}
		if quote.Offering.InstanceType != quoteFallback().InstanceType || quote.HourlyUSD != 0.061 {
			t.Fatalf("fallback quote = %+v", quote)
		}
		r.requireReadOnly(quoteFallback(), 2)
	})

	t.Run("occupied", func(t *testing.T) {
		r := newQuoteRig(t)
		r.host.sample.Boxes = []spotBox{{
			Region: "us-west-2", Name: "gates-1", Instance: "i-1", Token: "t",
			State: "running", Market: "spot", Price: "0.04",
		}}
		_, err := r.quote(quotePrimary())
		requireRefused(t, err, "occupied")
		r.requireReadOnly(quotePrimary(), 1)
	})

	t.Run("wrong-class", func(t *testing.T) {
		// A class that is not the authorized operation launcher is refused
		// before any read.
		r := newQuoteRig(t)
		r.auth.Class.Retire = []string{"adapter", "destroy"}
		_, err := r.quote(quotePrimary())
		requireRefused(t, err, "launcher class")
		r.requireReadOnly(quotePrimary(), 0)

		// A reply naming another class is refused after the reads.
		r = newQuoteRig(t)
		r.offer(quotePrimary(), func(reply *spotOfferingReply) { reply.Class = "other-class" })
		_, err = r.quote(quotePrimary())
		requireRefused(t, err, "another class")
		r.requireReadOnly(quotePrimary(), 2)
	})

	t.Run("wrong-zone", func(t *testing.T) {
		// Offerings outside the approved type, region or zone are refused
		// before any read.
		for _, other := range []SpotOffering{
			{InstanceType: quotePrimary().InstanceType, Region: "us-west-2", Zone: "us-west-2b"},
			{InstanceType: "m8a.2xlarge", Region: "us-west-2", Zone: "us-west-2a"},
			{InstanceType: quotePrimary().InstanceType, Region: "us-east-1", Zone: "us-east-1a"},
		} {
			r := newQuoteRig(t)
			_, err := r.quote(other)
			requireRefused(t, err, "not in the approved selection")
			r.requireReadOnly(other, 0)
		}

		// A reply naming another zone is refused after the reads.
		r := newQuoteRig(t)
		r.offer(quotePrimary(), func(reply *spotOfferingReply) { reply.Zone = "us-west-2b" })
		_, err := r.quote(quotePrimary())
		requireRefused(t, err, "another zone")
		r.requireReadOnly(quotePrimary(), 2)
	})

	t.Run("unavailable", func(t *testing.T) {
		r := newQuoteRig(t)
		r.offer(quotePrimary(), func(reply *spotOfferingReply) { reply.Offerings = 0 })
		_, err := r.quote(quotePrimary())
		requireRefused(t, err, "unavailable in zone")
		r.requireReadOnly(quotePrimary(), 2)

		r = newQuoteRig(t)
		r.offer(quotePrimary(), func(reply *spotOfferingReply) { reply.Prices = nil })
		_, err = r.quote(quotePrimary())
		requireRefused(t, err, "no spot price")
		r.requireReadOnly(quotePrimary(), 2)
	})

	t.Run("stale", func(t *testing.T) {
		r := newQuoteRig(t)
		r.host.onOffer = func() { r.clock = r.clock.Add(2 * time.Minute) }
		_, err := r.quote(quotePrimary())
		requireRefused(t, err, "stale")
		r.requireReadOnly(quotePrimary(), 2)
	})

	t.Run("ambiguous", func(t *testing.T) {
		r := newQuoteRig(t)
		r.offer(quotePrimary(), func(reply *spotOfferingReply) { reply.Prices = []string{"0.0420", "0.0530"} })
		_, err := r.quote(quotePrimary())
		requireRefused(t, err, "ambiguous spot price")
		r.requireReadOnly(quotePrimary(), 2)

		r = newQuoteRig(t)
		r.offer(quotePrimary(), func(reply *spotOfferingReply) { reply.Offerings = 2 })
		_, err = r.quote(quotePrimary())
		requireRefused(t, err, "ambiguous in zone")
		r.requireReadOnly(quotePrimary(), 2)
	})

	t.Run("invalid-price", func(t *testing.T) {
		for _, price := range []string{"0", "-0.01", "NaN", "+Inf", "1e999", "abc", ""} {
			r := newQuoteRig(t)
			r.offer(quotePrimary(), func(reply *spotOfferingReply) { reply.Prices = []string{price} })
			_, err := r.quote(quotePrimary())
			requireRefused(t, err, "invalid spot price")
			r.requireReadOnly(quotePrimary(), 2)
		}
	})

	t.Run("above-limit", func(t *testing.T) {
		r := newQuoteRig(t)
		r.offer(quotePrimary(), func(reply *spotOfferingReply) { reply.Prices = []string{"0.25"} })
		_, err := r.quote(quotePrimary())
		requireRefused(t, err, "approved hourly limit")
		r.requireReadOnly(quotePrimary(), 2)
	})

	t.Run("provider-error", func(t *testing.T) {
		r := newQuoteRig(t)
		r.host.readErr = errors.New("launcher exited 1")
		_, err := r.quote(quotePrimary())
		requireRefused(t, err, "offering read failed")
		r.requireReadOnly(quotePrimary(), 2)

		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		_, err = r.auth.Quote(canceled, &r.sel, quotePrimary())
		if !errors.Is(err, errOfferingRefused) {
			t.Fatalf("canceled read err = %v", err)
		}
		if r.host.launches != 0 {
			t.Fatalf("launches = %d", r.host.launches)
		}
	})
}
