package redact

import (
	"regexp"
	"strings"
)

const masked = "[redacted]"

const valueName = `(?i)(?:[\w.-]*[_-])?(?:token|password|passwd|secret|api[_-]?key|access[_-]?key|credentials?|authorization|auth|private[_-]?key)`

var (
	// Keep a quoted HTTP header separate from the rest of a shell line: the
	// general text redactor deliberately consumes everything to the newline.
	scriptHeader = regexp.MustCompile(
		`(?i)(?:'(?:(?:proxy-)?authorization|x-api-key):[^'\r\n]*'|"(?:(?:proxy-)?authorization|x-api-key):[^"\r\n]*")`,
	)
	secretValue = regexp.MustCompile(
		`(?i)((?:\b` + valueName + `|(?:^|\s)(?:-u|--user))["']?(?:[ \t]*[=:]\s*|[ \t]+)(?:(?:bearer|basic)\s+)?)` +
			`(?:"(?:[^"\\]|\\.)*"|'[^']*'|[^\s;&|"']+)`,
	)
	secretFlag = regexp.MustCompile(
		`(?i)(?:^|\s)(?:--?` + valueName + `|` + valueName + `\s*[:=]|-u|--user|bearer|basic)\s*$`,
	)
	urlPassword = regexp.MustCompile(`(://[^\s/:]+:)[^\s@]+@`)
	bearerValue = regexp.MustCompile(`(?i)(\b(?:bearer|basic)\s+)[^\s;|&"']+`)
)

func safeArgument(arg string) string {
	headers := scriptHeader.FindAllStringIndex(arg, -1)
	if len(headers) == 0 || strings.Contains(arg, "PRIVATE KEY") {
		return SignalText(arg)
	}
	var out strings.Builder
	offset := 0
	for _, span := range headers {
		out.WriteString(SignalText(arg[offset:span[0]]))
		out.WriteByte(arg[span[0]])
		out.WriteString(Text(arg[span[0]+1 : span[1]-1]))
		out.WriteByte(arg[span[1]-1])
		offset = span[1]
	}
	out.WriteString(SignalText(arg[offset:]))
	return out.String()
}

// SignalText masks credentials in a fleet signal.
func SignalText(text string) string {
	text = Text(text)
	text = urlPassword.ReplaceAllString(text, "${1}"+masked+"@")
	text = bearerValue.ReplaceAllString(text, "${1}"+masked)
	return secretValue.ReplaceAllString(text, "${1}"+masked)
}

// Argv processes complete arguments, before clipping script text or splitting a page.
// A credential can occupy the next word, or the word after an auth scheme.
func Argv(argv []string) []string {
	out := make([]string, len(argv))
	hide := false
	for i, arg := range argv {
		value := strings.TrimSpace(arg)
		switch {
		case hide && (value == "=" || value == ":" || strings.EqualFold(value, "bearer") || strings.EqualFold(value, "basic")):
			out[i] = arg
		case hide:
			out[i] = masked
			hide = false
		case strings.EqualFold(value, "Authorization:") || strings.EqualFold(value, "X-API-Key:") || strings.EqualFold(value, "Proxy-Authorization:"):
			out[i] = arg
			hide = true
		default:
			out[i] = safeArgument(arg)
			hide = secretFlag.MatchString(value)
		}
	}
	return out
}
