package delivery

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// Quotes may delimit individual arguments in an explicitly introduced argv.
// Keep the rest of the turn, including any enclosing quotation or report,
// subject to the ordinary direct-instruction check.
func (choice shipChoice) repositoryInstruction(words string) (string, bool) {
	clause, direct := instructionClause(words, choice.Intent, choice.Target)
	if direct || choice.Action != shipControl {
		return clause, direct
	}
	var i v1.ShippingInstruction
	if protojson.Unmarshal([]byte(choice.Details), &i) != nil || i.Binding == nil {
		return "", false
	}
	intent := strings.TrimSpace(choice.Intent)
	before, after, found := strings.Cut(strings.TrimSpace(words), intent)
	start := commandIntro.FindStringIndex(intent)
	if !found || start == nil || !literalBindingCommand(intent, i.Binding.Command) {
		return "", false
	}
	prefix := intent[:start[1]]
	if !shipLiteral(prefix, choice.Target) || !shipLiteral(prefix, i.Binding.Id) {
		return "", false
	}
	masked := prefix + "argv"
	_, ok := instructionClause(before+masked+after, masked, choice.Target)
	return intent, ok
}

var commandIntro = regexp.MustCompile(`(?i)(?:^|\s)(?:to|command:?|argv:?|using)\s+`)

// Compare complete vectors, keeping quotes as delimiters only. No shell
// expansion, interpolation or evaluation takes place.
func literalBindingCommand(words string, argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	start := commandIntro.FindStringIndex(words)
	if start == nil {
		joined := strings.Join(argv, " ")
		return slices.Equal(argv, strings.Fields(joined)) && shipLiteral(words, joined)
	}
	rest := strings.TrimSpace(words[start[1]:])
	for _, arg := range argv {
		var ok bool
		rest, ok = takeArgument(rest, arg)
		if !ok || rest != "" && strings.TrimLeftFunc(rest, unicode.IsSpace) == rest {
			return false
		}
		rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
	}
	return rest == ""
}

func takeArgument(text, arg string) (string, bool) {
	for _, pair := range []string{"\"\"", "“”", "‘’", "''"} {
		marks := []rune(pair)
		if strings.HasPrefix(text, string(marks[0])) {
			if strings.ContainsRune(arg, marks[1]) {
				return "", false
			}
			return strings.CutPrefix(text, string(marks[0])+arg+string(marks[1]))
		}
	}
	if arg == "" || strings.IndexFunc(arg, unicode.IsSpace) >= 0 || quotedTurn(arg) {
		return "", false
	}
	return strings.CutPrefix(text, arg)
}
