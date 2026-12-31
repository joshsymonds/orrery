// Package ownerintent checks the provenance of words cited by a conversation.
package ownerintent

import (
	"slices"
	"strings"
	"unicode"
)

// Reported recognizes explicitly reported speech and examples.
func Reported(clause string) bool {
	// A reporting verb may introduce the instruction with a colon.
	normalized := " " + strings.ToLower(strings.ReplaceAll(clause, ": ", " ")) + " "
	for _, cue := range []string{" said ", " wrote ", " asked me to ", " example:", " example ", " or the other ", " told me to "} {
		if strings.Contains(normalized, cue) {
			return true
		}
	}
	return false
}

// Quoted recognizes delimited quotations and examples in a turn.
// The model judges meaning, including any indirect speech without delimiters.
func Quoted(words string) bool {
	if strings.ContainsAny(words, "\"“”`‘«»「」『』") {
		return true
	}
	for line := range strings.Lines(words) {
		if strings.HasPrefix(strings.TrimSpace(line), ">") {
			return true
		}
	}
	var previous rune
	for _, r := range words {
		if (r == '\'' || r == '’') && !unicode.IsLetter(previous) && !unicode.IsDigit(previous) {
			return true
		}
		previous = r
	}
	return false
}

// Names reports a complete literal target in the instruction.
func Names(words, name string) bool {
	return slices.ContainsFunc(strings.Fields(words), func(token string) bool {
		return strings.Trim(token, "(),:;!") == name || strings.TrimSuffix(token, ".") == name
	})
}

// Directive keeps the non-question part of a verified turn. Callers still
// authenticate and consume the entire message. Names occurring only in a
// question never identify a destination.
func Directive(words string) string {
	words = strings.TrimSpace(words)
	if !strings.Contains(words, "?") {
		return words
	}
	if Quoted(words) || Reported(strings.Join(strings.Fields(words), " ")) {
		return ""
	}
	var kept []string
	var sentence []string
	for _, word := range strings.Fields(words) {
		sentence = append(sentence, word)
		switch word[len(word)-1] {
		case '?':
			sentence = nil
		case '.', '!':
			kept = append(kept, sentence...)
			sentence = nil
		}
	}
	return strings.Join(append(kept, sentence...), " ")
}
