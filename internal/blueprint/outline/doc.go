// Package outline is the one grammar every blueprint printer writes and every reader parses. An outline is a set of
// documents, one for each artifact of a design, and each document is a list of keyed regions, one region to a line.
// A region is a box or a line of the artifact that a capture can name: its key, its kind, its target text and its
// attributes. Regions nest by indentation under the document they belong to.
//
// The grammar, line by line. A document line and a region line are the only lines. A blank line is skipped by Parse,
// and Print writes none:
//
//	document ID [looks=FINGERPRINT]
//	  KEY KIND "TEXT" [NAME="VALUE"]...
//
// A document line starts at column 0 with the word document, then the document's ID. It may end with its looks
// fingerprint, looks=FINGERPRINT, which a document without one leaves out. The regions of a document are the region
// lines below its document line, before the next document line.
//
// A region line is indented by two spaces for each level it is nested at. A region at the first level is indented two
// spaces under its document line; a region at level n+1 is indented 2(n+1) spaces under the nearest region above it
// at level n. A line may be nested one level deeper than the line above it, and no deeper. Indentation is spaces only;
// a tab in it is refused.
//
// The fields of a line are separated by exactly one space. They are these:
//
//   - A word is one or more letters, digits, '.', '-' or '_'. A document's ID and a region's KEY are words. A KEY is
//     unique within its document, and a repeat is refused.
//   - A looks FINGERPRINT is a word that may also hold ':', such as sha256:0a1b2c.
//   - KIND is one of the kinds Kinds returns: the Inks of the blueprint language in
//     web/visual/wireframe/round11/alchemy/blueprint.js, in the order the language gives them.
//   - TEXT is a double-quoted string. It is the region's target text, the text it reads once the design is built, and
//     it is written by QuoteText, which is also how orrery.v1.Region's text prints in this grammar.
//   - NAME is a word that starts with a lowercase letter and holds only lowercase letters, digits and '_'. Its VALUE is
//     a double-quoted string. A NAME is unique within its region. The attributes keep the order they are written in.
//
// A double-quoted string is written with the escapes of strconv.Quote, and read with strconv.Unquote, so a quote, a
// backslash, a newline or any other control character inside it is escaped, and reads back unchanged. A line must be
// valid UTF-8.
//
// Parse reads a text in this grammar and returns its Outline. It refuses a text with any malformed line, and returns a
// ParseError: one fault for each refused line, in line order, with the line's number, from 1, and why. A refused line
// is left out. The regions under a refused region line are left out with it, but the lines under it are still
// checked, so each of their faults is named too. The regions under a refused document line are checked the same way
// and left out, with no fault of their own. A region line before any document line is refused.
//
// Print writes an Outline in this grammar, and Parse reads back what Print writes unchanged. Print refuses what the
// grammar cannot hold, with the reason: an ID, a KEY, a NAME or a looks FINGERPRINT that is not a word of the grammar,
// a KIND that Kinds does not name, a KEY that repeats within its document, or a NAME that repeats within its region.
package outline
