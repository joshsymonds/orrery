package delivery

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func TestSchedulerQuotedProjectApostrophe(t *testing.T) {
	const name = "Rock 'n' Roll"
	const request = `Prefer "Rock 'n' Roll" on builder`
	projects := projectNames(map[string]string{"rock": "/" + name})
	snap := fleet.Snapshot{Hosts: []fleet.HostStatus{{Host: schedulerBuilder()}}}
	for _, tc := range []struct {
		words string
		allow bool
	}{
		{request, true},
		{"They said: " + request, false},
		{"“" + request + "”", false},
	} {
		c := Controller{Scheduler: scriptedScheduling(projectAnswer("prefer", name, tc.words))}
		d, err := c.decideScheduling(t.Context(), "turn", tc.words, "", snap, projects)
		if err != nil {
			t.Fatal(err)
		}
		if tc.allow {
			if d.Change == nil || d.Change.Project != "rock" {
				t.Errorf("%q wanted preference for rock, got %+v, %q", tc.words, d.Change, d.Reply)
			}
		} else if d.Change != nil {
			t.Errorf("%q unexpectedly changed policy: %+v", tc.words, d.Change)
		}
	}
}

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
