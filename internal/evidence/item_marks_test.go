package evidence

import (
	"encoding/json"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// sourcedItem is a well-formed capture item that reads two invented sources at pinned commits and is read after
// release.
func sourcedItem() Item {
	return edit(captureItem(), func(i *Item) {
		i.Sources = []Source{
			{Path: "internal/mangle/widget.go", Commit: "5e1a0c7"},
			{Path: "docs/mangle.md", Commit: "9b4d2f3"},
		}
		i.AfterRelease = true
	})
}

func TestMagnumEngineEvidenceItemSourcesAndMark(t *testing.T) {
	t.Parallel()
	t.Run("proto fields round-trip", func(t *testing.T) {
		t.Parallel()
		in := &enginev1.EvidenceItem{
			Capture: []string{"scripts/gate", "--quick"},
			Limit:   60,
			Kind:    "capture",
			Sources: []*enginev1.EvidenceSource{
				{Path: "internal/mangle/widget.go", Commit: "5e1a0c7"},
			},
			AfterRelease: true,
		}
		data, err := proto.Marshal(in)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		var out enginev1.EvidenceItem
		if err := proto.Unmarshal(data, &out); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if !proto.Equal(in, &out) {
			t.Errorf("round-trip = %v, want %v", &out, in)
		}
		source := out.GetSources()
		if !out.GetAfterRelease() || len(source) != 1 ||
			source[0].GetPath() != "internal/mangle/widget.go" || source[0].GetCommit() != "5e1a0c7" {
			t.Errorf("round-trip read after_release %v and sources %v, want the mark and the one source",
				out.GetAfterRelease(), source)
		}
	})
	t.Run("an item without sources or the mark encodes as it did", func(t *testing.T) {
		t.Parallel()
		const stored = `{"capture":["scripts/gate","--quick"],"limit":60,"artifacts":["out/report.json"],` +
			`"supplied":null,"conclusion":"the gate holds","judge":"a reviewer reads the report","kind":"capture"}`
		data, err := json.Marshal(captureItem())
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		if string(data) != stored {
			t.Errorf("Marshal = %s, want the stored form %s", data, stored)
		}
	})
	t.Run("an item with sources and the mark round-trips through JSON", func(t *testing.T) {
		t.Parallel()
		const text = `{"capture":["scripts/gate","--quick"],"limit":60,"artifacts":["out/report.json"],` +
			`"supplied":null,"conclusion":"the gate holds","judge":"a reviewer reads the report","kind":"capture",` +
			`"sources":[{"path":"internal/mangle/widget.go","commit":"5e1a0c7"},` +
			`{"path":"docs/mangle.md","commit":"9b4d2f3"}],"after_release":true}`
		item, back := storedForm(t, text)
		if back != text {
			t.Errorf("written back as %s, want %s", back, text)
		}
		if want := sourcedItem().Sources; !slices.Equal(item.Sources, want) || !item.AfterRelease {
			t.Errorf("read sources %v and after_release %v, want %v and true", item.Sources, item.AfterRelease, want)
		}
	})
	t.Run("Check accepts the mark on a capture item and on a test item", func(t *testing.T) {
		t.Parallel()
		for name, item := range map[string]Item{
			"capture": sourcedItem(),
			"test": edit(testItem(), func(i *Item) {
				i.AfterRelease = true
			}),
		} {
			if got := Check(item); got != nil {
				t.Errorf("Check(%s item marked after_release) = %q, want nil", name, got)
			}
		}
	})
	t.Run("Check refuses the mark on a supplied, closure or kindless item, with a line", func(t *testing.T) {
		t.Parallel()
		const (
			markRule     = "; only a test or capture item is read after release"
			suppliedLine = "after_release: set on a supplied item" + markRule
			closureMark  = "after_release: set on a closure item" + markRule
			kindlessLine = "after_release: set on an item with no kind" + markRule
		)
		cases := []struct {
			name string
			item Item
			want []string
		}{
			{
				name: "supplied",
				item: edit(suppliedItem(), func(i *Item) { i.AfterRelease = true }),
				want: []string{suppliedLine},
			},
			{
				name: "closure",
				item: edit(captureItem(), func(i *Item) {
					i.Kind = KindClosure
					i.AfterRelease = true
				}),
				want: []string{closureLine, closureMark},
			},
			{
				name: "kindless",
				item: edit(captureItem(), func(i *Item) {
					i.Kind = ""
					i.AfterRelease = true
				}),
				want: []string{"kind: none, name test, capture or supplied", kindlessLine},
			},
		}
		for _, tc := range cases {
			if got := Check(tc.item); !slices.Equal(got, tc.want) {
				t.Errorf("%s: Check() = %q, want %q", tc.name, got, tc.want)
			}
		}
		marked := edit(closureItem(), func(i *Item) { i.AfterRelease = true })
		if got, want := CheckTask(marked), []string{closureMark}; !slices.Equal(got, want) {
			t.Errorf("CheckTask(closure item marked after_release) = %q, want %q", got, want)
		}
	})
}
