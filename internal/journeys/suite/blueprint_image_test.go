package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

func blueprintImage() journeys.Scenario {
	d := newDelivery()
	d.prompt = "Make the greeting say hello and match design/hello.png with --banner."
	d.files["main.go"], d.files["greeting_test.go"] = bannerProgram, bannerTest
	d.configure = func() error {
		drawing, err := bannerDrawing()
		d.files["design/hello.png"] = drawing
		return err
	}
	d.propose = func(ctx context.Context, call director.Call, repo, host string, when time.Time) error {
		return director.ProposeBanner(ctx, call, repo, host, when, *d.initial.Load())
	}
	d.participant = d.bannerTurn
	sc := assignedProposal(d, blueprintCommands)
	sc.Name, sc.Smoke = "blueprint-image", false
	return sc
}

func (d *delivery) bannerReference(t *turn) ([]byte, error) {
	if !strings.Contains(t.Prompt, "## Accepted Blueprints") || !strings.Contains(t.Prompt, "banner@1") {
		return nil, fmt.Errorf("%s did not receive the banner", t.role)
	}
	q := map[string]any{"version": 1, "plan": 1, "part": "blueprint", "key": "banner"}
	if t.role == "director" {
		q["contract"] = director.ContractID
	} else {
		q["change"] = director.ChangeID
	}
	read := func() ([]byte, error) {
		in, err := json.Marshal(q)
		if err != nil {
			return nil, err
		}
		return t.call(in, ordinaryOrrery, "tool", "plan_get")
	}
	raw, err := read()
	var page struct{ Blueprint json.RawMessage }
	var got enginev1.DesignBlueprint
	if err != nil || json.Unmarshal(raw, &page) != nil || protojson.Unmarshal(page.Blueprint, &got) != nil ||
		!proto.Equal(&got, director.Banner(*d.initial.Load())) {
		return nil, fmt.Errorf("%s cannot read the agreed banner", t.role)
	}
	q["part"], q["reference"] = "reference", 0
	out, err := read()
	if err != nil {
		return nil, err
	}
	pin, err := witness.ReadPNG(out)
	if err != nil {
		return nil, fmt.Errorf("%s reading original: %w", t.role, err)
	}
	if string(pin) != d.files[got.GetReferences()[0].GetPath()] {
		return nil, errors.New("the pinned PNG changed")
	}
	return pin, nil
}

// Expect two different PNG encodings of the same hand-drawn pixels. Returning
// the original in place of an actual program capture must fail this fixture.
func compareBanner(pin, capture []byte) error {
	want, err := png.Decode(bytes.NewReader(pin))
	if err != nil {
		return fmt.Errorf("decode banner reference: %w", err)
	}
	got, err := png.Decode(bytes.NewReader(capture))
	if err != nil {
		return fmt.Errorf("decode banner capture: %w", err)
	}
	if bytes.Equal(pin, capture) {
		return errors.New("the capture duplicates the original file")
	}
	if got.Bounds() != want.Bounds() {
		return fmt.Errorf("banner bounds %v, want %v", got.Bounds(), want.Bounds())
	}
	for y := range want.Bounds().Dy() {
		for x := range want.Bounds().Dx() {
			if color.RGBAModel.Convert(got.At(x, y)) != color.RGBAModel.Convert(want.At(x, y)) {
				return fmt.Errorf("banner differs at pixel (%d,%d)", x, y)
			}
		}
	}
	return nil
}

func (d *delivery) bannerTurn(ctx context.Context, t *turn) (string, error) {
	if t.role == "director" && strings.Contains(t.Prompt, d.prompt) {
		return d.standard(ctx, t)
	}
	pin, err := d.bannerReference(t)
	if err != nil {
		return "", err
	}
	var capture []byte
	t.onRead = func(in, out []byte) {
		var q stepmcp.ProofQuery
		if json.Unmarshal(in, &q) == nil && q.Kind == "artifact" && q.Name == "claims/0/banner.png" &&
			q.Run != "" && q.ObservationID != "" && q.Snapshot != "" {
			capture = out
		}
	}
	compare := func() error {
		data, readErr := witness.ReadPNG(capture)
		if readErr != nil {
			return fmt.Errorf("%s reading retained banner: %w", t.role, readErr)
		}
		return compareBanner(pin, data)
	}
	switch t.role {
	case "verifier":
		if err := d.noPublication(ctx); err != nil {
			return "", err
		}
		p, err := parseOrdinaryReview(t.Prompt)
		if err != nil {
			return "", err
		}
		raw, err := reviewWithChanges(
			ctx,
			t,
			p,
			func(call witness.Call, brief ordinaryBrief) ([]ordinaryChallenge, error) {
				checks, err := ordinaryChanges(call, brief)
				if err != nil {
					return nil, err
				}
				ch := ordinaryChallenge{Source: "agreement", Duty: "conformance",
					Challenge: "Does --banner render the accepted lettering?",
					Finding:   "The rendered glyphs and spacing match banner@1."}
				if mismatch := compare(); mismatch != nil {
					ch.Blocking, ch.Finding = true, mismatch.Error()
				}
				return append(checks, ch), nil
			},
		)
		if err != nil {
			return "", err
		}
		t.Structured = raw
		return string(raw), observeParticipant(t, string(raw))
	case "director":
		t.beforeJudgment = compare
	}
	return d.standard(ctx, t)
}

// Controls for the independent comparison. A copied pin and a changed
// drawing must both fail even if the greeting's text test passed.
func TestBannerComparison(t *testing.T) {
	t.Parallel()
	drawing, err := bannerDrawing()
	if err != nil {
		t.Fatal(err)
	}
	pin := []byte(drawing)
	src, err := png.Decode(bytes.NewReader(pin))
	if err != nil {
		t.Fatal(err)
	}
	got := image.NewGray(src.Bounds())
	draw.Draw(got, got.Bounds(), src, image.Point{}, draw.Src)
	encode := func() []byte {
		var buf bytes.Buffer
		if err := png.Encode(&buf, got); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	if err := compareBanner(pin, encode()); err != nil {
		t.Fatal(err)
	}
	got.SetGray(0, 0, color.Gray{})
	for name, data := range map[string][]byte{"missing": nil, "copied": pin, "altered": encode()} {
		if compareBanner(pin, data) == nil {
			t.Errorf("accepted %s capture", name)
		}
	}
}
