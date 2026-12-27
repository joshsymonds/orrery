package capture

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/redact"
)

const (
	// MaxText bounds the text of a Result, in bytes.
	MaxText = 64 << 10
	maxText = MaxText
	// omitted marks where text was left out.
	omitted = "\n[output omitted]\n"
	// masked stands in for each credential, as it does in package redact.
	masked = "[redacted]"
)

// secretName matches the end of a name whose value is a credential: DB_PASSWORD, accessToken, client-secret.
const secretName = `(?:token|password|passwd|passphrase|secret|credentials?|_auth` +
	`|(?:api|access|private|secret|signing|encryption)[_-]?key)`

const secretValue = `(?:((?:=[ \t]*)?")(?:[^"\\\r\n]|\\.)+("?)|((?:=[ \t]*)?')[^'\r\n]+('?)` +
	`|(?:\\+["']|[\[{]["']?)?[^\s"'=\[\]{}][^\s"']*)`

var (
	// Each pattern keeps its first group. It also keeps the quotes in its later groups, so quoted text still parses.

	// assignedSecret matches a named credential's value after =, : or :=, quoted or bare. A bare value may start with
	// an escaped quote, as JSON inside a JSON string has, or with a list or object. An empty value stays, and so does
	// an expression after := or ==, which is source text.
	assignedSecret = regexp.MustCompile(`(?i)(` + secretName + `\\*["']?[ \t]*[=:][ \t]*)` + secretValue)
	// In prose, colons introduce explanations and JSON examples. Only treat a direct NAME=value as an assignment.
	proseSecret = regexp.MustCompile(`(?i)(` + secretName + `=)` + secretValue)
	// flagSecret matches the value of a command line flag that names a credential.
	flagSecret = regexp.MustCompile(`(?i)((?:^|\s)--?[\w.-]*` + secretName + `[ \t]+)[^\s-]\S*`)
	// userSecret matches the NAME:PASSWORD of a -u or --user flag.
	userSecret = regexp.MustCompile(`((?:^|\s)(?:-u|--user)[ \t=]+)[^\s:]+:\S+`)
	// urlSecret matches the password of a URL.
	urlSecret = regexp.MustCompile(`(://[^\s/:@]*:)[^\s/@]+(@)`)
	// bearerSecret matches a bearer token outside a header line. Shorter words after bearer are prose.
	bearerSecret = regexp.MustCompile(`(?i)(\bbearer\s+)[\w.~+/=-]{16,}`)
	// tokenSecret matches tokens known by their form that package redact does not.
	tokenSecret = regexp.MustCompile(`\beyJ[\w-]{8,}\.eyJ[\w-]{8,}\.[\w-]*` +
		`|AGE-SECRET-KEY-1[0-9A-Z]{20,}|glpat-[\w-]{20,}|npm_[A-Za-z0-9]{30,}|AIza[\w-]{35}|sk_live_[A-Za-z0-9]{16,}`)
)

// Sanitize returns text fit to retain: credentials replaced by [redacted], invalid UTF-8 and NUL bytes replaced by
// U+FFFD, and the middle left out when the text is over 64 KiB. Sanitizing the result again changes nothing. Redaction
// recognizes names and forms, so it cannot find a credential that has neither. ExitCode and Host stay zero.
func Sanitize(text string) Result {
	return bounded(Mask(text))
}

// Summary bounds authored text using the same limit as captured output.
func Summary(text string) string {
	return bounded(Prose(text)).Text
}

func bounded(text string, redacted bool) Result {
	if len(text) <= maxText {
		return Result{Text: text, Redacted: redacted}
	}
	return Result{Text: ends(text, text), Truncated: true, Redacted: redacted}
}

// Mask makes text storable, replaces its credentials and reports whether it found any.
func Mask(text string) (string, bool) {
	return mask(text, assignedSecret)
}

// Prose preserves discussion of credential fields in owner and model text.
func Prose(text string) (string, bool) {
	return mask(text, proseSecret)
}

func mask(text string, assignment *regexp.Regexp) (string, bool) {
	text = strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\x00", "\uFFFD")
	out := redact.Text(text)
	out = assignment.ReplaceAllString(out, "${1}${2}${4}"+masked+"${3}${5}")
	out = flagSecret.ReplaceAllString(out, "${1}"+masked)
	out = userSecret.ReplaceAllString(out, "${1}"+masked)
	out = urlSecret.ReplaceAllString(out, "${1}"+masked+"${2}")
	out = bearerSecret.ReplaceAllString(out, "${1}"+masked)
	out = tokenSecret.ReplaceAllLiteralString(out, masked)
	return out, out != text
}

// ends returns the start of head and the end of tail around the omitted mark, within maxText.
func ends(head, tail string) string {
	const half = (maxText - len(omitted)) / 2
	head = head[:min(half, len(head))]
	// A cut inside a character leaves part of it at the end of head or at the start of tail.
	for r, size := utf8.DecodeLastRuneInString(head); r == utf8.RuneError && size == 1; {
		head = head[:len(head)-1]
		r, size = utf8.DecodeLastRuneInString(head)
	}
	tail = tail[max(0, len(tail)-half):]
	for tail != "" && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return head + omitted + tail
}

// Argument applies the same credential rules to a flag and its separate
// value as to a single command line. Mask the whole value even if it
// contains spaces. Other arguments retain their original boundaries.
func Argument(previous, value string) Result {
	if strings.HasPrefix(previous, "-") {
		pair := previous + " " + value
		if flagSecret.MatchString(pair) || userSecret.MatchString(pair) {
			return Result{Text: masked, Redacted: true}
		}
	}
	return Sanitize(value)
}
