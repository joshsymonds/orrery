package push

import (
	"encoding/json"
	"maps"
	"os"
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
)

// designPayloadsPath is the fixture shared with the app test, which pushes the same payloads: a design's question, its
// proposed contract, a released epic, and the clear of the question.
const designPayloadsPath = "testdata/design_payloads.json"

// designPayloads is the decoded fixture: the exact payload objects.
type designPayloads struct {
	Question map[string]string `json:"question"`
	Contract map[string]string `json:"contract"`
	Released map[string]string `json:"released"`
	Clear    map[string]string `json:"clear"`
}

func loadDesignPayloads(t *testing.T) designPayloads {
	t.Helper()
	data, err := os.ReadFile(designPayloadsPath)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture designPayloads
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	return fixture
}

// fixtureDesign is the synthetic design the fixture's notices belong to.
const fixtureDesign = "demo-0a1b2c3/tide-alerts"

func TestPushDesignNoticePayloadsMatchFixture(t *testing.T) {
	t.Parallel()
	fixture := loadDesignPayloads(t)
	cases := map[string]struct {
		note Notification
		want map[string]string
	}{
		"question": {
			note: Notification{
				Host:           "synthetic-host",
				Project:        "Tide alerts · Q2",
				State:          protocol.StateWaiting,
				Summary:        "Which port do the office's alerts go to?",
				Block:          "question",
				BlockRef:       "Q2",
				Time:           1700000200,
				Design:         fixtureDesign,
				DesignQuestion: "Q2",
			},
			want: fixture.Question,
		},
		"contract": {
			note: Notification{
				Host: "synthetic-host", Project: "Office alerts", State: protocol.StateWaiting,
				Summary: "proposed, waiting for you to accept or set it aside", Time: 1700000210,
				Design: fixtureDesign, DesignContract: "demo-0a1b2c3/office-alerts",
			},
			want: fixture.Contract,
		},
		"released": {
			note: Notification{
				Host: "synthetic-host", Project: "Change feed", State: protocol.StateDone, Summary: "epic released",
				Silent: true, Time: 1700000220, Design: fixtureDesign, DesignEpic: "demo-0a1b2c3/change-feed",
			},
			want: fixture.Released,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			body, err := boundedPayload(tc.note)
			if err != nil {
				t.Fatalf("boundedPayload: %v", err)
			}
			if got := decodePayload(t, body); !maps.Equal(got, tc.want) {
				t.Errorf("payload = %v, want exactly %v", got, tc.want)
			}
		})
	}
}

func TestPushDesignClearPayloadMatchesFixture(t *testing.T) {
	t.Parallel()
	body, err := clearPayload(
		Clear{Host: "synthetic-host", Seen: 1700000300, Design: fixtureDesign, DesignQuestion: "Q2"},
	)
	if err != nil {
		t.Fatalf("clearPayload: %v", err)
	}
	if got, want := decodePayload(t, body), loadDesignPayloads(t).Clear; !maps.Equal(got, want) {
		t.Errorf("clear payload = %v, want exactly %v", got, want)
	}
}
