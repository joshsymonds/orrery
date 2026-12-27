package delivery

import (
	"net/url"
	"strings"
	"unicode"
)

// The decision supplies a verbatim clause, never a paraphrase or an
// instruction extracted from quoted material. A literal target can itself
// be quoted. A separate question neither supplies nor cancels authority.
func directInstruction(words, intent, target string) bool {
	words, intent = strings.TrimSpace(words), strings.TrimSpace(intent)
	if intent == "" || !strings.HasPrefix(words, intent) {
		return false
	}
	tail := strings.TrimSpace(strings.TrimPrefix(words, intent))
	if tail != "" {
		if !strings.HasSuffix(intent, ".") && !strings.HasPrefix(tail, ".") {
			return false
		}
		tail = strings.TrimSpace(strings.TrimPrefix(tail, "."))
		if tail != "" && !strings.HasSuffix(tail, "?") {
			return false
		}
	}
	clause := unquoteTarget(intent, target)
	if quotedTurn(clause) {
		return false
	}
	for _, token := range strings.Fields(clause) {
		if strings.Contains(token, "?") {
			u, err := url.Parse(token)
			if err != nil || u.Host == "" || u.RawQuery == "" {
				return false
			}
		}
	}
	return !reportedClause(clause)
}

func reportedClause(clause string) bool {
	normalized := " " + strings.ToLower(strings.Join(strings.Fields(clause), " ")) + " "
	for _, cue := range []string{" said ", " wrote ", " asked me to ", " example:", " example ", " or the other ", " told me to "} {
		if strings.Contains(normalized, cue) {
			return true
		}
	}
	return false
}

// The model judges meaning. Delimited quotations and examples cannot be
// evidence of a direct instruction, even if the model treats them as one.
func quotedTurn(words string) bool {
	if strings.ContainsAny(words, "\"“”`‘«»") {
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

func unquoteTarget(intent, target string) string {
	clause := intent
	if target != "" {
		for _, pair := range []string{"\"\"", "“”", "‘’", "''", "``", "«»"} {
			marks := []rune(pair)
			clause = strings.ReplaceAll(clause, string(marks[0])+target+string(marks[1]), target)
		}
	}
	return clause
}
