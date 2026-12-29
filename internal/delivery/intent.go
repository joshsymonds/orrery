package delivery

import (
	"strings"
	"unicode"
)

// The decision supplies a verbatim clause, never a paraphrase or an
// instruction extracted from quoted material. A literal target can itself
// be quoted. A separate question neither supplies nor cancels authority.
func directInstruction(words, intent, target string) bool {
	_, ok := instructionClause(words, intent, target)
	return ok
}

func instructionClause(words, intent, target string) (string, bool) {
	return instructionWithProject(words, intent, target, "")
}

func instructionWithProject(words, intent, target, project string) (string, bool) {
	intent = strings.TrimSpace(intent)
	before, after, found := strings.Cut(strings.TrimSpace(words), intent)
	if intent == "" || !found || !questionPrefix(before) || !questionSuffix(intent, after) {
		return "", false
	}
	// Retain adjacent punctuation even if omitted by the model. A period
	// can be part of a literal address.
	if strings.HasPrefix(after, ".") {
		intent += "."
	}
	clause := unquoteTarget(unquoteTarget(intent, target), project)
	if project != "" && strings.Trim(strings.TrimPrefix(clause, project), ".,!") == "" {
		return "", false
	}
	// An isolated quotation of the target supplies no instruction.
	if clause != intent && strings.Trim(strings.TrimPrefix(clause, target), ".,!") == "" {
		return "", false
	}
	// A project name can contain quotation marks or a reporting phrase.
	// Mask only the delimited name so surrounding quotations and reports count.
	prose := clause
	if project != "" {
		prose = unquoteTarget(replaceQuotedTarget(intent, project, "_"), target)
	}
	if quotedTurn(prose) {
		return "", false
	}
	return clause, checkInstruction(prose, target)
}

func checkInstruction(clause, target string) bool {
	tokens := strings.Fields(clause)
	for j, token := range tokens {
		// An enrolled name can itself be a reporting cue. Mask one
		// whole literal only, leaving any surrounding report intact.
		if target != "" && strings.EqualFold(strings.Trim(token, "(),.:;!"), target) {
			tokens[j] = "_"
			target = ""
			continue
		}
		if strings.Contains(token, "?") && !answerData(token) {
			return false
		}
	}
	return !reportedClause(strings.Join(tokens, " "))
}

func questionPrefix(before string) bool {
	if before == "" {
		return true
	}
	prefix := strings.TrimSpace(before)
	return prefix != before && strings.HasSuffix(prefix, "?") && !quotedTurn(prefix)
}

func questionSuffix(intent, after string) bool {
	tail := strings.TrimSpace(after)
	if tail == "" {
		return true
	}
	if !strings.HasSuffix(intent, ".") && !strings.HasPrefix(tail, ".") {
		return false
	}
	tail = strings.TrimSpace(strings.TrimPrefix(tail, "."))
	return tail == "" || strings.HasSuffix(tail, "?")
}

func reportedClause(clause string) bool {
	// A reporting verb may introduce the instruction with a colon.
	normalized := " " + strings.ToLower(strings.ReplaceAll(clause, ": ", " ")) + " "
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

func unquoteTarget(intent, target string) string {
	return replaceQuotedTarget(intent, target, target)
}

func replaceQuotedTarget(intent, target, replacement string) string {
	clause := intent
	if target != "" {
		for _, pair := range []string{"\"\"", "“”", "‘’", "''", "``", "«»", "「」", "『』"} {
			marks := []rune(pair)
			clause = strings.ReplaceAll(clause, string(marks[0])+target+string(marks[1]), replacement)
		}
	}
	return clause
}
