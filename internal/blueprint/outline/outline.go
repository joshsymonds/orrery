package outline

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// indentWidth is the number of spaces a level of nesting is indented by.
const indentWidth = 2

// The words of the document line, and the reasons Parse gives for a line that is not one.
const (
	docWord    = "document"
	looksWord  = "looks"
	docForm    = "a document line is document ID [looks=FINGERPRINT]"
	looksForm  = "looks=FINGERPRINT, a word of letters, digits, '.', '-', '_' or ':'"
	regionForm = `a region line is KEY KIND "TEXT" [NAME="VALUE"]...`
	attrForm   = `an attribute is NAME="VALUE", with a NAME of lowercase letters, digits and '_'`
)

// Kind is the kind of a region: how the blueprint language draws it.
type Kind string

// Kinds returns the region kinds in the order the blueprint language names them: the Inks of B.LANGUAGE in
// web/visual/wireframe/round11/alchemy/blueprint.js. It is the one list of kinds the grammar holds.
func Kinds() []Kind {
	return []Kind{"was", "goes", "todo", "skel", "plan", "wash", "set", "two", "wont", "var"}
}

// Attr is one attribute of a region: its name and its value.
type Attr struct {
	Name  string
	Value string
}

// Region is one keyed region of a document: its key, its kind, its target text, its attributes, and the regions nested
// under it.
type Region struct {
	Key      string
	Kind     Kind
	Text     string
	Attrs    []Attr
	Children []Region
}

// Document is the outline of one artifact: its ID, its looks fingerprint when it has one, and its regions.
type Document struct {
	ID      string
	Looks   string
	Regions []Region
}

// Outline is a set of documents, in the order they are written.
type Outline struct {
	Documents []Document
}

// Fault is one line Parse refused: its line number, from 1, and why.
type Fault struct {
	Line   int
	Reason string
}

// ParseError is every fault Parse found, in line order. It is the error Parse returns for a text it refuses.
type ParseError []Fault

// Error names each fault with its line, one to a line.
func (faults ParseError) Error() string {
	lines := make([]string, len(faults))
	for i, fault := range faults {
		lines[i] = fmt.Sprintf("line %d: %s", fault.Line, fault.Reason)
	}
	return strings.Join(lines, "\n")
}

// QuoteText returns text in the grammar's form for a text: a double-quoted string, with the escapes strconv.Quote
// writes. It is how a region's TEXT and an attribute's VALUE are written. It is also how orrery.v1.Region's text, the
// target text of a region, prints in this grammar, and Parse reads it back unchanged.
func QuoteText(text string) string {
	return strconv.Quote(text)
}

// Print writes o in the grammar of the package and returns the text. It refuses a value the grammar cannot hold, with
// the reason: a document ID, key, attribute name or looks fingerprint that is not a word of the grammar, a kind that
// Kinds does not name, a key that repeats within its document, or an attribute name that repeats within its region.
// Parse reads back what Print writes.
func Print(o Outline) (string, error) {
	var out strings.Builder
	for _, doc := range o.Documents {
		if !bareWord(doc.ID, "") {
			return "", fmt.Errorf("document ID %q is not letters, digits, '.', '-' or '_'", doc.ID)
		}
		out.WriteString(docWord + " " + doc.ID)
		if doc.Looks != "" {
			if !bareWord(doc.Looks, ":") {
				return "", fmt.Errorf(
					"document %s: looks fingerprint %q is not a word of letters, digits, '.', '-', '_' or ':'",
					doc.ID,
					doc.Looks,
				)
			}
			out.WriteString(" " + looksWord + "=" + doc.Looks)
		}
		out.WriteByte('\n')
		if err := printRegions(&out, doc.Regions, 1, map[string]bool{}); err != nil {
			return "", fmt.Errorf("document %s: %w", doc.ID, err)
		}
	}
	return out.String(), nil
}

// printRegions writes regions, nested at depth, and the regions under each of them. keys holds the keys already written
// in the document.
func printRegions(out *strings.Builder, regions []Region, depth int, keys map[string]bool) error {
	for _, region := range regions {
		if !bareWord(region.Key, "") {
			return fmt.Errorf("key %q is not letters, digits, '.', '-' or '_'", region.Key)
		}
		if keys[region.Key] {
			return fmt.Errorf("key %q repeats a region of its document", region.Key)
		}
		keys[region.Key] = true
		if !isKind(string(region.Kind)) {
			return fmt.Errorf("region %s: kind %q is not one of %s", region.Key, region.Kind, kindList())
		}
		out.WriteString(strings.Repeat(" ", indentWidth*depth) + region.Key + " " + string(region.Kind) + " " +
			QuoteText(region.Text))
		if err := printAttrs(out, region); err != nil {
			return err
		}
		out.WriteByte('\n')
		if err := printRegions(out, region.Children, depth+1, keys); err != nil {
			return err
		}
	}
	return nil
}

// printAttrs writes the attributes of region after its text, in the order they are given.
func printAttrs(out *strings.Builder, region Region) error {
	names := map[string]bool{}
	for _, attr := range region.Attrs {
		if !attrName(attr.Name) {
			return fmt.Errorf("region %s: attribute %q is not a name of lowercase letters, digits and '_'",
				region.Key, attr.Name)
		}
		if names[attr.Name] {
			return fmt.Errorf("region %s: attribute %s is given twice", region.Key, attr.Name)
		}
		names[attr.Name] = true
		out.WriteString(" " + attr.Name + "=" + QuoteText(attr.Value))
	}
	return nil
}

// Parse reads text in the grammar of the package and returns the outline it holds. It refuses a text with a malformed
// line and returns a ParseError, one fault for each refused line, each with its line number and why. Parse continues
// past a refused line, so every fault is named. A refused line is left out with the regions under it, and the lines
// under it are still checked. The outline is empty when the error is not nil.
func Parse(text string) (Outline, error) {
	state := &parser{keys: map[string]bool{}}
	for i, line := range strings.Split(text, "\n") {
		state.addLine(i+1, line)
	}
	state.closeTo(0)
	if len(state.faults) > 0 {
		return Outline{}, state.faults
	}
	return Outline{Documents: state.docs}, nil
}

// frame is an open region of the parse: the region, and whether it is refused, so the regions under it are dropped.
type frame struct {
	region  Region
	dropped bool
}

// parser holds the state of one Parse: the documents read so far, the open regions, and the faults.
type parser struct {
	docs    []Document
	faults  ParseError
	stack   []*frame        // the open regions; stack[i] is at level i+1
	keys    map[string]bool // the keys of the regions of the current document that are kept
	lineNo  int             // the number of the line being read
	started bool            // a document line has been read, kept or refused
	dropDoc bool            // the current document is refused, or no document has been read
}

// addLine reads line number no, which is line, and adds it to the outline or refuses it.
func (p *parser) addLine(no int, line string) {
	if strings.TrimSpace(line) == "" {
		return
	}
	p.lineNo = no
	indent := len(line) - len(strings.TrimLeft(line, " "))
	body := line[indent:]
	if indent == 0 && strings.HasPrefix(body, docWord) {
		p.document(body)
		return
	}
	reason := layoutFault(line, indent)
	if indent < indentWidth && reason == "" {
		reason = "a region line must be indented under a document line"
	}
	reason = p.enter(max(indent/indentWidth, 1), reason)
	region, why := p.region(body, reason)
	dropped := why != "" || p.dropDoc || p.topDropped()
	if !dropped {
		p.keys[region.Key] = true
	}
	if why != "" {
		p.fault(why)
	}
	p.stack = append(p.stack, &frame{region: region, dropped: dropped})
}

// layoutFault returns why the line, which is indented by indent spaces, is malformed in its layout, or "" when it is not.
func layoutFault(line string, indent int) string {
	switch {
	case !utf8.ValidString(line):
		return "the line is not valid UTF-8"
	case strings.HasPrefix(line[indent:], "\t"):
		return "a tab in the indentation: indent with spaces, two a level"
	case indent%indentWidth != 0:
		return "the indentation is not two spaces a level"
	}
	return ""
}

// enter closes the open regions that a line at depth does not nest under, and returns the reason the line is malformed,
// reason, or the reason for its depth. A line nested more than one level past the region above it is refused, and its
// regions are placed one level under that region.
func (p *parser) enter(depth int, reason string) string {
	if depth > len(p.stack)+1 {
		if reason == "" {
			reason = "a region is indented past the region above it: go one level, two spaces, at a time"
		}
		depth = len(p.stack) + 1
	}
	p.closeTo(depth - 1)
	return reason
}

// region reads the region line body. A line already malformed by its layout, reason, is not read. It returns the region
// and the reason the line is refused, or "".
func (p *parser) region(body, reason string) (Region, string) {
	if reason != "" {
		return Region{}, reason
	}
	region, why := parseRegion(body)
	switch {
	case why != "":
		return region, why
	case !p.started:
		return region, "a region line must come under a document line"
	case p.keys[region.Key]:
		return region, fmt.Sprintf("key %q repeats a region of its document", region.Key)
	}
	return region, ""
}

// document reads a document line, body, which closes the regions of the document before it.
func (p *parser) document(body string) {
	p.closeTo(0)
	p.started = true
	p.keys = map[string]bool{}
	doc, reason := parseDocument(body)
	if reason != "" {
		p.fault(reason)
		p.dropDoc = true
		return
	}
	p.dropDoc = false
	p.docs = append(p.docs, doc)
}

// closeTo ends the open regions above level n, and hands each kept one to the region or document it is nested in.
func (p *parser) closeTo(n int) {
	for len(p.stack) > n {
		top := p.stack[len(p.stack)-1]
		p.stack = p.stack[:len(p.stack)-1]
		if top.dropped {
			continue
		}
		if len(p.stack) > 0 {
			parent := p.stack[len(p.stack)-1]
			parent.region.Children = append(parent.region.Children, top.region)
			continue
		}
		doc := &p.docs[len(p.docs)-1]
		doc.Regions = append(doc.Regions, top.region)
	}
}

// topDropped reports whether the innermost open region is refused.
func (p *parser) topDropped() bool {
	return len(p.stack) > 0 && p.stack[len(p.stack)-1].dropped
}

// fault records a fault on the line being read.
func (p *parser) fault(reason string) {
	p.faults = append(p.faults, Fault{Line: p.lineNo, Reason: reason})
}

// parseDocument reads a document line, body: the word document, its ID, and optionally its looks fingerprint. It returns
// the document with no regions, or the reason it is malformed.
func parseDocument(body string) (Document, string) {
	word, rest, found := strings.Cut(body, " ")
	if word != docWord || !found {
		return Document{}, docForm
	}
	id, looks, hasLooks := strings.Cut(rest, " ")
	if !bareWord(id, "") {
		return Document{}, fmt.Sprintf("document ID %q is not letters, digits, '.', '-' or '_'", id)
	}
	doc := Document{ID: id}
	if !hasLooks {
		return doc, ""
	}
	name, value, _ := strings.Cut(looks, "=")
	if name != looksWord || !bareWord(value, ":") {
		return Document{}, looksForm
	}
	doc.Looks = value
	return doc, ""
}

// parseRegion reads a region line, body, with its indentation removed. It returns the region with no children, or the
// reason it is malformed.
func parseRegion(body string) (Region, string) {
	var region Region
	key, rest, ok := strings.Cut(body, " ")
	if !ok {
		return region, regionForm
	}
	if !bareWord(key, "") {
		return region, fmt.Sprintf("key %q is not letters, digits, '.', '-' or '_'", key)
	}
	region.Key = key
	kind, rest, ok := strings.Cut(rest, " ")
	if !ok {
		return region, regionForm
	}
	if !isKind(kind) {
		return region, fmt.Sprintf("kind %q is not one of %s", kind, kindList())
	}
	region.Kind = Kind(kind)
	text, rest, reason := cutQuoted(rest)
	if reason != "" {
		return region, reason
	}
	region.Text = text
	for rest != "" {
		var sep bool
		if rest, sep = strings.CutPrefix(rest, " "); !sep {
			return region, "fields are separated by one space"
		}
		name, after, found := strings.Cut(rest, "=")
		if !found || !attrName(name) {
			return region, attrForm
		}
		value, after, why := cutQuoted(after)
		if why != "" {
			return region, why
		}
		if slices.ContainsFunc(region.Attrs, func(attr Attr) bool { return attr.Name == name }) {
			return region, fmt.Sprintf("attribute %s is given twice", name)
		}
		region.Attrs = append(region.Attrs, Attr{Name: name, Value: value})
		rest = after
	}
	return region, ""
}

// cutQuoted reads the double-quoted string at the start of text. It returns the string's value, what follows it, and the
// reason it is malformed, if it is.
func cutQuoted(text string) (string, string, string) {
	if !strings.HasPrefix(text, `"`) {
		return "", "", "a text is a double-quoted string"
	}
	for i := 1; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '"':
			value, err := strconv.Unquote(text[:i+1])
			if err != nil {
				return "", "", fmt.Sprintf("the string %s has a bad escape", text[:i+1])
			}
			return value, text[i+1:], ""
		}
	}
	return "", "", "a double-quoted string is not closed"
}

// isKind reports whether s is one of the kinds Kinds returns.
func isKind(s string) bool {
	return slices.Contains(Kinds(), Kind(s))
}

// kindList names the kinds, in order, for a reason.
func kindList() string {
	kinds := Kinds()
	names := make([]string, len(kinds))
	for i, kind := range kinds {
		names[i] = string(kind)
	}
	return strings.Join(names, ", ")
}

// bareWord reports whether s is a non-empty word of letters, digits, '.', '-' and '_', and of any byte in extra.
func bareWord(s, extra string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if isWordByte(c) || strings.IndexByte(extra, c) >= 0 {
			continue
		}
		return false
	}
	return true
}

// isWordByte reports whether c is a letter, a digit, '.', '-' or '_'.
func isWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_'
}

// attrName reports whether s is an attribute name: a lowercase letter, then lowercase letters, digits and '_'.
func attrName(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' {
			continue
		}
		return false
	}
	return true
}
