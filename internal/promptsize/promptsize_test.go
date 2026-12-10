package promptsize

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// sectionsOf reads a Size's sections as a map and checks that no name is listed twice.
func sectionsOf(t *testing.T, s Size) map[string]int64 {
	t.Helper()
	got := map[string]int64{}
	for _, sec := range s.Sections {
		if _, dup := got[sec.Name]; dup {
			t.Errorf("section %q is listed twice", sec.Name)
		}
		got[sec.Name] = sec.Bytes
	}
	return got
}

// checkSections fails unless s has exactly the sections in want, with those bytes.
func checkSections(t *testing.T, s Size, want map[string]int64) {
	t.Helper()
	got := sectionsOf(t, s)
	if len(got) != len(want) || len(s.Sections) != len(want) {
		t.Errorf("sections = %v, want %v", s.Sections, want)
	}
	for name, b := range want {
		if got[name] != b {
			t.Errorf("section %q = %d bytes, want %d (all sections %v)", name, got[name], b, s.Sections)
		}
	}
}

// TestPromptSizeTotalBytes: the total is every byte of the prompt, and bytes before the first heading that are in no
// labeled list belong to no section, so the headings' bytes are the total less the preface.
func TestPromptSizeTotalBytes(t *testing.T) {
	t.Parallel()
	const preface = "Preface.\n"
	text := preface + "## Plan\nSteps:\n1. build\n2. test\n\nNotes:\nkept\n## Ship\nDone.\n"
	s := Measure(text)
	if s.Bytes != 68 || s.Bytes != int64(len(text)) {
		t.Errorf("Bytes = %d, want %d", s.Bytes, len(text))
	}
	var headings int64
	for _, sec := range s.Sections {
		if !strings.Contains(sec.Name, " / ") {
			headings += sec.Bytes
		}
	}
	if want := s.Bytes - int64(len(preface)); headings != want {
		t.Errorf("heading bytes = %d, want the total less the preface, %d", headings, want)
	}
}

// TestPromptSizeBytesPerHeadingAndList: each `## ` heading runs to the next heading and includes the labeled lists
// under it; each list runs to the next label, blank line or heading, and the blank line is in no list.
func TestPromptSizeBytesPerHeadingAndList(t *testing.T) {
	t.Parallel()
	s := Measure("Preface.\n## Plan\nSteps:\n1. build\n2. test\n\nNotes:\nkept\n## Ship\nDone.\n")
	checkSections(t, s, map[string]int64{
		"Plan":         45,
		"Plan / Steps": 24,
		"Plan / Notes": 12,
		"Ship":         14,
	})
	if s.Heading() != "Plan" {
		t.Errorf("Heading() = %q, want %q", s.Heading(), "Plan")
	}
}

// TestPromptSizeFoldsDigitRuns: every run of digits in a name becomes `#`, so headings and lists that differ only in
// their numbers are one section whose bytes add.
func TestPromptSizeFoldsDigitRuns(t *testing.T) {
	t.Parallel()
	s := Measure("## T12 tries\nStep 3:\nfail\n## T13 tries\nStep 4:\nfail\nretry\n")
	checkSections(t, s, map[string]int64{
		"T# tries":          58,
		"T# tries / Step #": 32,
	})
	if s.Heading() != "T# tries" {
		t.Errorf("Heading() = %q, want %q", s.Heading(), "T# tries")
	}
}

// TestPromptSizeWithoutHeadings: a prompt with no heading is measured by its labeled lists alone, each named by its
// label, and Heading is empty.
func TestPromptSizeWithoutHeadings(t *testing.T) {
	t.Parallel()
	text := "Inputs:\nthe spec\n\nOutputs:\nthe diff\nand a note\n\nProse after the lists.\n"
	s := Measure(text)
	if s.Bytes != int64(len(text)) {
		t.Errorf("Bytes = %d, want %d", s.Bytes, len(text))
	}
	checkSections(t, s, map[string]int64{"Inputs": 17, "Outputs": 29})
	if s.Heading() != "" {
		t.Errorf("Heading() = %q, want empty", s.Heading())
	}
}

// TestPromptSizeHeadingIgnoresPrefaceLists: a labeled list before the first heading can be the largest section, and
// Largest counts it, but Heading still names the largest heading.
func TestPromptSizeHeadingIgnoresPrefaceLists(t *testing.T) {
	t.Parallel()
	s := Measure("Inputs:\nfirst item here\n## Tiny\nx\n")
	if s.Heading() != "Tiny" {
		t.Errorf("Heading() = %q, want %q", s.Heading(), "Tiny")
	}
	if top := s.Largest(1); len(top) != 1 || top[0] != (Section{Name: "Inputs", Bytes: 24}) {
		t.Errorf("Largest(1) = %v, want the preface list Inputs at 24 bytes", top)
	}
}

// TestPromptSizeLargestOrder: Largest gives the n largest sections by bytes, ties broken by name, and every section when
// n is more than their count.
func TestPromptSizeLargestOrder(t *testing.T) {
	t.Parallel()
	s := Measure("Preface.\n## Plan\nSteps:\n1. build\n2. test\n\nNotes:\nkept\n## Ship\nDone.\n")
	order := []Section{
		{Name: "Plan", Bytes: 45},
		{Name: "Plan / Steps", Bytes: 24},
		{Name: "Ship", Bytes: 14},
		{Name: "Plan / Notes", Bytes: 12},
	}
	for n := range order {
		got := s.Largest(n)
		if len(got) != n {
			t.Errorf("Largest(%d) has %d sections, want %d", n, len(got), n)
		}
		for i := range got {
			if got[i] != order[i] {
				t.Errorf("Largest(%d)[%d] = %v, want %v", n, i, got[i], order[i])
			}
		}
	}
	if got := s.Largest(10); len(got) != len(order) {
		t.Errorf("Largest(10) has %d sections, want all %d: %v", len(got), len(order), got)
	}

	tied := Measure("## B\nxx\n## A\nxx\n")
	if got := tied.Largest(1); len(got) != 1 || got[0] != (Section{Name: "A", Bytes: 8}) {
		t.Errorf("Largest(1) = %v, want the tie broken to A at 8 bytes", got)
	}
}

// TestPromptSizeCutsNamesTo80Bytes: a section name longer than 80 bytes is cut to 80, and the heading it names is cut
// the same way.
func TestPromptSizeCutsNamesTo80Bytes(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 100)
	s := Measure("## " + long + "\nbody\n")
	want := strings.Repeat("a", 80)
	checkSections(t, s, map[string]int64{want: int64(len("## ") + len(long) + len("\nbody\n"))})
	if s.Heading() != want {
		t.Errorf("Heading() = %d bytes, want the 80-byte cut name", len(s.Heading()))
	}
}

// TestPromptSizeCutNamesStayValidUTF8: a name is cut at a character boundary, so a rune that straddles byte 80 is
// dropped whole, and invalid UTF-8 becomes U+FFFD before the cut, so the name and its Heading stay valid and at most
// 80 bytes.
func TestPromptSizeCutNamesStayValidUTF8(t *testing.T) {
	t.Parallel()
	// The name is 79 ASCII bytes and then é, whose two bytes are 79 and 80: byte 80 is the cut and is inside é.
	straddle := "## a" + strings.Repeat("x", 78) + "é tail\nbody\n"
	s := Measure(straddle)
	want := "a" + strings.Repeat("x", 78)
	checkSections(t, s, map[string]int64{want: int64(len(straddle))})
	if s.Heading() != want {
		t.Errorf("Heading() = %q, want the 79-byte prefix before é", s.Heading())
	}

	// Each invalid byte is its own run, so each becomes one U+FFFD: "x\uFFFD" is 4 bytes and 20 of them fill 80 bytes
	// exactly. Cutting the raw bytes first would keep 40 of them, which is more than 80 bytes once replaced.
	invalid := "## " + strings.Repeat("x\xff", 60) + "\nbody\n"
	s = Measure(invalid)
	want = strings.Repeat("x\uFFFD", 20)
	for _, sec := range s.Sections {
		if !utf8.ValidString(sec.Name) || len(sec.Name) > 80 {
			t.Errorf("section name %q is not valid UTF-8 of at most 80 bytes", sec.Name)
		}
	}
	if s.Heading() != want {
		t.Errorf("Heading() = %q, want %q", s.Heading(), want)
	}
}
