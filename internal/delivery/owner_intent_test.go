package delivery

import "testing"

func TestOwnerInstructionContext(t *testing.T) {
	for _, tt := range []struct {
		words, intent, target string
		allow                 bool
	}{
		{"What is running? Reserve builder for an hour.", "Reserve builder for an hour.", "builder", true},
		{"Reserve “example” for an hour", "Reserve “example” for an hour", "example", true},
		{"Reserve said for an hour", "Reserve said for an hour", "said", true},
		{"They said reserve “said”", "They said reserve “said”", "said", false},
		{"Reserve builder. What does “light” mean?", "Reserve builder.", "builder", true},
		{"“What is running? Reserve builder. Why?”", "Reserve builder.", "builder", false},
		{"They said reserve builder", "They said reserve builder", "builder", false},
		{"What did they say? “Reserve builder”", "Reserve builder", "builder", false},
	} {
		if directInstruction(tt.words, tt.intent, tt.target) != tt.allow {
			t.Errorf("words %q intent %q", tt.words, tt.intent)
		}
	}
}
