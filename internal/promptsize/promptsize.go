// Package promptsize measures a prompt's bytes in total and by section, so that a prompt Claude refuses as too long can
// name the sections that made it large. A section is a top-level `## ` heading with everything up to the next heading,
// or a labelled list: a line ending in `:` with the lines under it, up to the next label, blank line or heading.
// Measure reads both, Size.Largest gives the largest of them, and Size.Heading names the largest heading.
package promptsize

import (
	"cmp"
	"slices"
	"strings"
)

// maxName is the longest a section name is kept; a longer name is cut to it.
const maxName = 80

// Section is one named part of a prompt and the bytes it takes. A heading's bytes include the labelled lists under it,
// so sections overlap; the bytes of the whole prompt are Size.Bytes.
type Section struct {
	Name  string
	Bytes int64
}

// Size is a prompt's total bytes, its sections with their names folded, and the folded name of its largest top-level
// heading.
type Size struct {
	Bytes    int64
	Sections []Section
	heading  string
}

// line is one line of a prompt: text[start:end] without its newline.
type line struct{ start, end int }

// Measure returns the bytes of text in total and by section. Bytes before the first heading that are in no labelled
// list belong to no section.
func Measure(text string) Size {
	lines := splitLines(text)
	var heads []int
	for i, l := range lines {
		if strings.HasPrefix(text[l.start:l.end], "## ") {
			heads = append(heads, i)
		}
	}

	var raw, headings []Section
	first := len(lines)
	if len(heads) > 0 {
		first = heads[0]
	}
	raw = appendLists(raw, text, lines, 0, first, "", false)
	for k, h := range heads {
		end := len(lines)
		if k+1 < len(heads) {
			end = heads[k+1]
		}
		name := strings.TrimSpace(text[lines[h].start+len("## ") : lines[h].end])
		hs := Section{Name: name, Bytes: int64(offset(text, lines, end) - lines[h].start)}
		headings = append(headings, hs)
		raw = append(raw, hs)
		raw = appendLists(raw, text, lines, h+1, end, name, true)
	}

	totals := map[string]int64{}
	for _, s := range raw {
		totals[normalName(s.Name)] += s.Bytes
	}
	sections := make([]Section, 0, len(totals))
	for name, b := range totals {
		sections = append(sections, Section{Name: name, Bytes: b})
	}
	slices.SortFunc(sections, func(a, b Section) int { return strings.Compare(a.Name, b.Name) })

	heading := ""
	var best int64 = -1
	for _, h := range headings {
		name := normalName(h.Name)
		if h.Bytes > best || (h.Bytes == best && name < heading) {
			best, heading = h.Bytes, name
		}
	}

	return Size{Bytes: int64(len(text)), Sections: sections, heading: heading}
}

// Largest returns the n largest sections, both headings and labelled lists, by bytes; ties are broken by name. It
// returns every section when n is more than their count.
func (s Size) Largest(n int) []Section {
	out := slices.Clone(s.Sections)
	slices.SortFunc(out, func(a, b Section) int {
		if a.Bytes != b.Bytes {
			return cmp.Compare(b.Bytes, a.Bytes)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out[:max(0, min(n, len(out)))]
}

// Heading returns the folded name of the largest top-level `## ` heading, or "" when the prompt has none. Labelled
// lists never count for it.
func (s Size) Heading() string {
	return s.heading
}

// splitLines returns the lines of text, each without its newline. A text that ends in a newline has no line after it.
func splitLines(text string) []line {
	var lines []line
	for start := 0; start < len(text); {
		end := len(text)
		next := len(text)
		if i := strings.IndexByte(text[start:], '\n'); i >= 0 {
			end = start + i
			next = end + 1
		}
		lines = append(lines, line{start: start, end: end})
		start = next
	}
	return lines
}

// offset is the byte where line i starts, or the end of text when i is past the last line.
func offset(text string, lines []line, i int) int {
	if i < len(lines) {
		return lines[i].start
	}
	return len(text)
}

// appendLists appends the labelled lists among lines from to to, which lie under a heading named heading when inHeading
// is set and before any heading otherwise. A list runs from its label line to the next label, blank line or to.
func appendLists(out []Section, text string, lines []line, from, to int, heading string, inHeading bool) []Section {
	for i := from; i < to; {
		s := text[lines[i].start:lines[i].end]
		if !strings.HasSuffix(s, ":") {
			i++
			continue
		}
		j := i + 1
		for j < to && !isBlank(text, lines[j]) && !isLabel(text, lines[j]) {
			j++
		}
		label := strings.TrimSpace(strings.TrimSuffix(s, ":"))
		name := label
		if inHeading {
			name = heading + " / " + label
		}
		out = append(out, Section{Name: name, Bytes: int64(offset(text, lines, j) - lines[i].start)})
		i = j
	}
	return out
}

func isBlank(text string, l line) bool {
	return strings.TrimSpace(text[l.start:l.end]) == ""
}

func isLabel(text string, l line) bool {
	return strings.HasSuffix(text[l.start:l.end], ":")
}

// normalName cuts a section name to maxName bytes and folds every run of digits in it to `#`.
func normalName(name string) string {
	if len(name) > maxName {
		name = name[:maxName]
	}
	var b strings.Builder
	inDigits := false
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= '0' && c <= '9' {
			if !inDigits {
				b.WriteByte('#')
			}
			inDigits = true
			continue
		}
		inDigits = false
		b.WriteByte(c)
	}
	return b.String()
}
