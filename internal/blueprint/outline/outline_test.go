package outline

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// roundTrip prints o, reads the text back, and checks that the read outline is o and that printing it again gives the
// same text. It returns the printed text. Every fixture is invented.
func roundTrip(t *testing.T, o Outline) string {
	t.Helper()
	text, err := Print(o)
	if err != nil {
		t.Fatalf("Print: %v", err)
	}
	back, err := Parse(text)
	if err != nil {
		t.Fatalf("Parse of the printed text: %v\ntext:\n%s", err, text)
	}
	if !reflect.DeepEqual(back, o) {
		t.Fatalf("Parse(Print(o)) = %#v, want %#v\ntext:\n%s", back, o, text)
	}
	again, err := Print(back)
	if err != nil {
		t.Fatalf("Print of the read outline: %v", err)
	}
	if again != text {
		t.Fatalf("printing the read outline gave %q, want %q", again, text)
	}
	return text
}

// TestOutlineGrammarRoundTripEveryKind prints an outline with one region of every kind the blueprint language
// names, and reads it back unchanged. The kinds are the ten Inks of B.LANGUAGE, in the order the language gives them.
func TestOutlineGrammarRoundTripEveryKind(t *testing.T) {
	t.Parallel()
	want := []Kind{"was", "goes", "todo", "skel", "plan", "wash", "set", "two", "wont", "var"}
	if got := Kinds(); !slices.Equal(got, want) {
		t.Fatalf("Kinds() = %v, want %v", got, want)
	}
	regions := make([]Region, 0, len(want))
	for i, k := range want {
		regions = append(regions, Region{
			Key:   fmt.Sprintf("cell-%02d", i+1),
			Kind:  k,
			Text:  fmt.Sprintf("invented %s text: \"quoted\", a tab\tand a second line\n", k),
			Attrs: []Attr{{Name: "epics", Value: "alpha beta"}, {Name: "at", Value: "1"}},
		})
	}
	o := Outline{Documents: []Document{{ID: "invented-sheet", Looks: "sha256:0a1b2c", Regions: regions}}}
	text := roundTrip(t, o)
	if got := strings.Count(text, "\n"); got != len(want)+1 {
		t.Errorf("the printed text has %d lines, want one line for the document and one for each kind", got)
	}
}

// TestOutlineGrammarNesting checks that regions nest by indentation: two spaces a level, a region under the nearest one
// above it a level out, with the printed text written exactly that way.
func TestOutlineGrammarNesting(t *testing.T) {
	t.Parallel()
	o := Outline{Documents: []Document{{ID: "invented-track", Regions: []Region{
		{Key: "hdr", Kind: "plan", Text: "Invented header", Children: []Region{
			{Key: "row", Kind: "wash", Text: "Invented row", Children: []Region{
				{Key: "cell", Kind: "set", Text: "Invented cell"},
			}},
			{Key: "tail", Kind: "todo", Text: "Invented tail"},
		}},
		{Key: "note", Kind: "was", Text: "Invented note"},
	}}}}
	text := roundTrip(t, o)
	want := "document invented-track\n" +
		"  hdr plan \"Invented header\"\n" +
		"    row wash \"Invented row\"\n" +
		"      cell set \"Invented cell\"\n" +
		"    tail todo \"Invented tail\"\n" +
		"  note was \"Invented note\"\n"
	if text != want {
		t.Fatalf("Print =\n%s\nwant\n%s", text, want)
	}
}

// TestOutlineGrammarLooksFingerprint checks that a document's looks fingerprint is written on its document line,
// and that a document without one has none and is written without it.
func TestOutlineGrammarLooksFingerprint(t *testing.T) {
	t.Parallel()
	o := Outline{Documents: []Document{
		{ID: "invented-looked", Looks: "sha256:0a1b2c3d", Regions: []Region{
			{Key: "box", Kind: "wont", Text: "Invented box"},
		}},
		{ID: "invented-plain", Regions: []Region{{Key: "box", Kind: "var", Text: "Invented box"}}},
	}}
	text := roundTrip(t, o)
	want := "document invented-looked looks=sha256:0a1b2c3d\n" +
		"  box wont \"Invented box\"\n" +
		"document invented-plain\n" +
		"  box var \"Invented box\"\n"
	if text != want {
		t.Fatalf("Print =\n%s\nwant\n%s", text, want)
	}
}

// TestOutlineGrammarMalformedLineRefused gives a text with one malformed line, and checks that Parse refuses it
// with that line's number and why. Each case is a line a printer never writes.
func TestOutlineGrammarMalformedLineRefused(t *testing.T) {
	t.Parallel()
	const head = "document invented-sheet\n  hdr plan \"Invented header\"\n"
	cases := []struct {
		name   string
		text   string
		line   int
		reason string
	}{
		{"unknown kind", head + `  cell bogus "Invented cell"` + "\n", 3, `kind "bogus" is not one of`},
		{"text not quoted", head + `  cell plan Invented` + "\n", 3, "double-quoted string"},
		{"text not closed", head + `  cell plan "Invented` + "\n", 3, "is not closed"},
		{"bad escape in text", head + `  cell plan "Invented \q cell"` + "\n", 3, "bad escape"},
		{"text missing", head + `  cell plan` + "\n", 3, "a region line is"},
		{"key not a word", head + `  cell/1 plan "Invented"` + "\n", 3, `key "cell/1" is not`},
		{"fields not one space apart", head + `  cell  plan "Invented"` + "\n", 3, `kind "" is not one of`},
		{"junk after text", head + `  cell plan "Invented"x` + "\n", 3, "fields are separated by one space"},
		{"attribute value not quoted", head + `  cell plan "Invented" epics=alpha` + "\n", 3, "double-quoted string"},
		{"attribute name not lowercase", head + `  cell plan "Invented" Epics="alpha"` + "\n", 3, "an attribute is"},
		{"attribute given twice", head + `  cell plan "Invented" epics="a" epics="b"` + "\n", 3,
			"attribute epics is given twice"},
		{"trailing space", head + `  cell plan "Invented" ` + "\n", 3, "an attribute is"},
		{"repeated key", head + `  hdr set "Invented again"` + "\n", 3, `key "hdr" repeats`},
		{"odd indentation", head + `   cell plan "Invented"` + "\n", 3, "two spaces a level"},
		{"tab in indentation", head + "  \tcell plan \"Invented\"\n", 3, "a tab in the indentation"},
		{"nested past its parent", head + `      cell plan "Invented"` + "\n", 3,
			"indented past the region above it"},
		{"region at column 0", head + `cell plan "Invented"` + "\n", 3, "must be indented under a document line"},
		{"region before any document", `  cell plan "Invented"` + "\n", 1,
			"must come under a document line"},
		{"text not valid UTF-8", head + "  cell plan \"Invented \xff\"\n", 3, "not valid UTF-8"},
		{"document line alone", "document\n", 1, "a document line is"},
		{"document ID not a word", "document invented/sheet\n", 1, `document ID "invented/sheet"`},
		{"looks fingerprint empty", "document invented-sheet looks=\n", 1, "looks=FINGERPRINT"},
		{"second field not looks", "document invented-sheet stamp=x\n", 1, "looks=FINGERPRINT"},
		{"document line with an extra field", "document invented-sheet looks=x extra\n", 1, "looks=FINGERPRINT"},
		{"document line that is not a document", "documentary invented-sheet\n", 1, "a document line is"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			faults := parseFaults(t, tc.text)
			if len(faults) != 1 {
				t.Fatalf("Parse found %d faults, want 1: %v", len(faults), faults)
			}
			if faults[0].Line != tc.line {
				t.Errorf("fault on line %d, want line %d", faults[0].Line, tc.line)
			}
			if !strings.Contains(faults[0].Reason, tc.reason) {
				t.Errorf("reason %q does not say %q", faults[0].Reason, tc.reason)
			}
		})
	}
}

// TestOutlineGrammarReportsEveryFault gives a text with three malformed lines, one of them under a refused line, and
// checks that Parse names each one with its line, in line order. The valid region under a refused line is not a fault.
func TestOutlineGrammarReportsEveryFault(t *testing.T) {
	t.Parallel()
	text := "document invented-sheet\n" +
		"  bad bogus \"Invented\"\n" +
		"    under plan \"Invented\"\n" +
		"    under2 bogus \"Invented\"\n" +
		"  good set \"Invented\"\n" +
		"  oddly  set \"Invented\"\n"
	faults := parseFaults(t, text)
	lines := make([]int, 0, len(faults))
	for _, f := range faults {
		lines = append(lines, f.Line)
	}
	if want := []int{2, 4, 6}; !slices.Equal(lines, want) {
		t.Fatalf("faults on lines %v, want %v: %v", lines, want, faults)
	}
	if err := parseErr(t, text); !strings.Contains(err.Error(), "line 4: ") {
		t.Errorf("the error %q does not name line 4", err)
	}
}

// TestOutlineGrammarRefusedDocumentChecksItsRegions gives a document line that is refused, with a valid region and
// a malformed one under it. The document line is named, the valid region is not a fault, and the malformed region
// is named too, since the lines under a refused document are still checked.
func TestOutlineGrammarRefusedDocumentChecksItsRegions(t *testing.T) {
	t.Parallel()
	faults := parseFaults(t, "document invented/sheet\n  cell set \"Invented\"\n  cell2 bogus \"Invented\"\n")
	lines := make([]int, 0, len(faults))
	for _, f := range faults {
		lines = append(lines, f.Line)
	}
	if want := []int{1, 3}; !slices.Equal(lines, want) {
		t.Fatalf("faults on lines %v, want %v: %v", lines, want, faults)
	}
}

// TestOutlineGrammarPrintRefusesWhatItCannotHold checks that Print refuses each value the grammar cannot write, rather
// than writing a text Parse would refuse.
func TestOutlineGrammarPrintRefusesWhatItCannotHold(t *testing.T) {
	t.Parallel()
	region := func(key string, kind Kind, attrs ...Attr) Region {
		return Region{Key: key, Kind: kind, Text: "Invented", Attrs: attrs}
	}
	cases := []struct {
		name string
		o    Outline
	}{
		{"document ID not a word", Outline{Documents: []Document{{ID: "invented sheet"}}}},
		{"looks fingerprint not a word", Outline{Documents: []Document{{ID: "d", Looks: "sha 256"}}}},
		{"key not a word", Outline{Documents: []Document{{ID: "d", Regions: []Region{region("a b", "set")}}}}},
		{
			"kind not one of the kinds",
			Outline{Documents: []Document{{ID: "d", Regions: []Region{region("a", "bogus")}}}},
		},
		{"key repeats in a document", Outline{Documents: []Document{{ID: "d", Regions: []Region{
			{Key: "a", Kind: "set", Text: "x", Children: []Region{region("a", "plan")}},
		}}}}},
		{"attribute name not lowercase", Outline{Documents: []Document{{ID: "d", Regions: []Region{
			region("a", "set", Attr{Name: "Epics", Value: "x"}),
		}}}}},
		{"attribute given twice", Outline{Documents: []Document{{ID: "d", Regions: []Region{
			region("a", "set", Attr{Name: "epics", Value: "x"}, Attr{Name: "epics", Value: "y"}),
		}}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if text, err := Print(tc.o); err == nil {
				t.Fatalf("Print = %q, want a refusal", text)
			}
		})
	}
}

// TestOutlineGrammarRegionTargetText prints a region's target text, which is orrery.v1.Region's text, through
// QuoteText. A text with quotes, a backslash, a tab, a newline and characters outside ASCII prints on its region's
// one line in the grammar's form, and reads back unchanged.
func TestOutlineGrammarRegionTargetText(t *testing.T) {
	t.Parallel()
	const target = "Invented \"target\" \\ reads:\tcafé ☕\nsecond line"
	o := Outline{
		Documents: []Document{{ID: "invented-sheet", Regions: []Region{{Key: "lbl", Kind: "set", Text: target}}}},
	}
	text := roundTrip(t, o)
	want := "document invented-sheet\n" +
		`  lbl set "Invented \"target\" \\ reads:\tcafé ☕\nsecond line"` + "\n"
	if text != want {
		t.Fatalf("Print =\n%s\nwant\n%s", text, want)
	}
	if got := QuoteText(target); got != `"Invented \"target\" \\ reads:\tcafé ☕\nsecond line"` {
		t.Errorf("QuoteText = %s", got)
	}
}

// parseFaults parses text, which must be refused, and returns its ParseError.
func parseFaults(t *testing.T, text string) ParseError {
	t.Helper()
	var faults ParseError
	if err := parseErr(t, text); !errors.As(err, &faults) {
		t.Fatalf("Parse error %v is not a ParseError", err)
	}
	return faults
}

// parseErr parses text, which must be refused, and returns the error.
func parseErr(t *testing.T, text string) error {
	t.Helper()
	o, err := Parse(text)
	if err == nil {
		t.Fatalf("Parse accepted the text, as %#v; want a refusal", o)
	}
	return err
}
