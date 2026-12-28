package delivery

import "testing"

func TestDirectInstruction(t *testing.T) {
	for _, tt := range []struct {
		words, intent, target string
		allow                 bool
	}{
		{"Give me “builder” for three hours", "", "builder", true},
		{"Reserve builder for three hours. When will that end?", "Reserve builder for three hours", "builder", true},
		{"Answer list/owner use https://example.org/a?b=c", "", "list/owner", true},
		{"Example:'lift that one'", "", "", false},
		{"Example:’lift that one’", "", "", false},
		{"Example:'lift that one'", "lift that one", "", false},
		{"They wrote: reserve builder", "reserve builder", "builder", false},
		{"They said reserve builder", "", "builder", false},
		{"Example:\n>Give me builder", "Give me builder", "builder", false},
		{"Give me builder?", "Give me builder", "builder", false},
		{"They said “Give me builder”", "Give me builder", "builder", false},
		{"`lift that one`", "", "", false},
		{"lift that one or the other", "", "", false},
		{"I'll need “builder” today", "", "builder", true},
	} {
		intent := tt.intent
		if intent == "" {
			intent = tt.words
		}
		if directInstruction(tt.words, intent, tt.target) != tt.allow {
			t.Errorf("words %q clause %q", tt.words, intent)
		}
	}
}
