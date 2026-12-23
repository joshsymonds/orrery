package capture

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestSanitizeMasksCredentials gives each credential shape an invented value that must not be retained.
func TestSanitizeMasksCredentials(t *testing.T) {
	t.Parallel()
	const jwt = "eyJhbGciOiJFWEFNUExF.eyJzdWIiOiJFWEFNUExF.EXAMPLEsignature"
	tests := []struct{ name, in, want string }{
		{"header", "Authorization: Bearer EXAMPLE one\nnext\n", "Authorization: [redacted]\nnext\n"},
		{"prefixed token", "using ghp_EXAMPLE0123456789abcdefABCDEF0123 now", "using [redacted] now"},
		{"private key", "a\n-----BEGIN PRIVATE KEY-----\nEXAMPLE\n-----END PRIVATE KEY-----\nb", "a\n[redacted]\nb"},
		{
			"environment",
			"PATH=/bin\nDB_PASSWORD=hunter2 x\nHOME=/home/user",
			"PATH=/bin\nDB_PASSWORD=[redacted] x\nHOME=/home/user",
		},
		{"yaml", "user: example\npassword: hunter2\n", "user: example\npassword: [redacted]\n"},
		{"quoted with spaces", `client_secret = "two words" # note`, `client_secret = "[redacted]" # note`},
		{"unclosed quote", "password='two words\nnext", "password='[redacted]\nnext"},
		{"json", `{"accessToken":"hunter2","empty":[]}`, `{"accessToken":"[redacted]","empty":[]}`},
		{"json escaped quote", `{"password":"hun\"ter2","n":1}`, `{"password":"[redacted]","n":1}`},
		{"json inside a string", `{"body":"{\"api_key\":\"hunter2\"}"}`, `{"body":"{\"api_key\":[redacted]"}"}`},
		{"assigned literal", `password := "hunter2"`, `password := "[redacted]"`},
		{"json list", `{"secret":["hunter2"],"n":1}`, `{"secret":[redacted]"],"n":1}`},
		{"signing key", "SECRET_KEY=hunter2", "SECRET_KEY=[redacted]"},
		{"npm auth", "//registry.example.test/:_authToken=hunter2", "//registry.example.test/:_authToken=[redacted]"},
		{"flag", "tool --api-key hunter2 --verbose", "tool --api-key [redacted] --verbose"},
		{"curl user", "curl -u example:hunter2 https://example.test", "curl -u [redacted] https://example.test"},
		{
			"url",
			"postgres://example:hunter2@db.example.test/list",
			"postgres://example:[redacted]@db.example.test/list",
		},
		{"url without a user", "redis://:hunter2@example.test", "redis://:[redacted]@example.test"},
		{"bearer", "sent bearer EXAMPLE0123456789abcdef ok", "sent bearer [redacted] ok"},
		{"jwt", "got " + jwt + " ok", "got [redacted] ok"},
		{"age key", "AGE-SECRET-KEY-1EXAMPLE0123456789EXAMPLE", "[redacted]"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Sanitize(tc.in)
			if got.Text != tc.want || !got.Redacted || got.Truncated {
				t.Fatalf("Sanitize(%q) = %+v, want text %q marked redacted only", tc.in, got, tc.want)
			}
			if again := Sanitize(got.Text); again.Text != got.Text {
				t.Errorf("sanitizing again changed %q to %q", got.Text, again.Text)
			}
		})
	}
}

// TestSanitizeKeepsEvidence covers text that talks about credentials without holding one. Masking it would
// destroy the observation.
func TestSanitizeKeepsEvidence(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"",
		"[null]\n",
		"0 cases selected\n",
		"ok  \texample.test/list\t0.01s [no tests to run]\n",
		"unexpected token } in JSON at position 4\n",
		"auth: permission denied",
		"basic usage: list [n]",
		"input_tokens: 512, max_tokens=4096",
		"token := lexer.next()\nif token == end {",
		`{"password":"","secret":[]}`,
		"http://localhost:8080/list?user=a@example.test",
		"systemctl --user status",
		"\x1b[32mPASS\x1b[0m caf\u00e9 \u2713\r\n",
	} {
		if got := Sanitize(text); got != (Result{Text: text}) {
			t.Errorf("Sanitize(%q) = %+v, want it unchanged", text, got)
		}
	}
}

// TestSanitizeStorableText: the text goes into a protobuf string and a PostgreSQL text column, which refuse invalid
// UTF-8 and NUL.
func TestSanitizeStorableText(t *testing.T) {
	t.Parallel()
	got := Sanitize("a\xffb\x00c").Text
	if want := "a\uFFFDb\uFFFDc"; got != want {
		t.Fatalf("Sanitize gives %q, want %q", got, want)
	}
}

// TestSanitizeBoundsAfterRedaction puts a credential across each place the text is cut. Cutting first would retain a
// fragment too short to recognize.
func TestSanitizeBoundsAfterRedaction(t *testing.T) {
	t.Parallel()
	const secret = "ghp_EXAMPLE0123456789abcdefABCDEF0123"
	for _, shift := range []int{0, 9, 18, 27, len(secret) - 1} {
		edge := strings.Repeat("\u00e9", (maxText/2-len(secret))/2) + strings.Repeat(".", shift)
		got := Sanitize("first " + edge + secret + strings.Repeat("-", maxText) + secret + edge + " last")
		if !got.Truncated || !got.Redacted {
			t.Fatalf("shift %d: truncated %t and redacted %t, want both", shift, got.Truncated, got.Redacted)
		}
		if len(got.Text) > maxText || !utf8.ValidString(got.Text) {
			t.Fatalf("shift %d: %d bytes, valid %t; want at most %d valid bytes",
				shift, len(got.Text), utf8.ValidString(got.Text), maxText)
		}
		if strings.Contains(got.Text, "ghp_") || strings.Contains(got.Text, "ABCDEF0123") {
			t.Fatalf("shift %d: a fragment of the credential was retained", shift)
		}
		if !strings.HasPrefix(got.Text, "first ") || !strings.HasSuffix(got.Text, " last") ||
			strings.Count(got.Text, omitted) != 1 {
			t.Fatalf("shift %d: want both ends around one %q", shift, omitted)
		}
		if again := Sanitize(got.Text); again.Text != got.Text {
			t.Fatalf("shift %d: sanitizing retained text cut it again", shift)
		}
	}
}
