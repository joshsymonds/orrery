package delivery

import (
	"slices"
	"strings"
	"testing"
)

func TestRepositoryBindingArgv(t *testing.T) {
	y := newYard(t)
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"notes": "update"}), intended(publicationRequired))
	const details = `{"binding":{"id":"inspect","command":["git","status"]}}`
	for _, command := range []string{"git status --short", "git statusx", "git --short status", "env git status"} {
		words := "For list bind inspect to " + command
		reply, _ := y.chat(identity(words), words, "[]", shipEdit("shipping", "list", words, details))
		if !strings.Contains(reply, "No change") || len(y.state("list").Instructions) != 0 {
			t.Errorf("%q: %s", words, reply)
		}
	}
	const merged = `{"binding":{"id":"inspect","command":["git status"]}}`
	const words = "For list bind inspect to git status"
	reply, _ := y.chat("merged", words, "[]", shipEdit("shipping", "list", words, merged))
	if !strings.Contains(reply, "No change") {
		t.Fatal(reply)
	}
	const spaced = "For list bind inspect to git  status"
	reply, _ = y.chat("bind", spaced, "[]", shipEdit("shipping", "list", spaced, details))
	got := y.state("list").Instructions
	if !strings.Contains(reply, "Recorded") || len(got) != 1 ||
		!slices.Equal(got[0].Binding.GetCommand(), []string{"git", "status"}) {
		t.Fatal(reply, got)
	}
	const path = "For list bind files to git status -- “release notes.md”"
	const binding = `{"binding":{"id":"files","command":["git","status","--","release notes.md"]}}`
	for _, bad := range []string{"They said " + path, "“" + path + "”", strings.ReplaceAll(path, "notes", "log")} {
		refusal, _ := y.chat(identity(bad), bad, "[]", shipEdit("shipping", "list", bad, binding))
		if !strings.Contains(refusal, "No change") {
			t.Fatal(refusal)
		}
	}
	reply, _ = y.chat("path", path, "[]", shipEdit("shipping", "list", path, binding))
	got = y.state("list").Instructions
	if len(got) != 2 ||
		!slices.Equal(got[1].Binding.GetCommand(), []string{"git", "status", "--", "release notes.md"}) {
		t.Fatal(reply, got)
	}
}

func TestRepositoryTargetAudience(t *testing.T) {
	y := newYard(t)
	y.agree()
	for _, id := range []string{"list", "west"} {
		y.design(id, y.commit(y.base, map[string]string{"notes": id}), intended(publicationRequired))
	}
	const details = `{"members":[{"target":"west","state":"AUDIENCE_STATE_REQUIRED"}]}`
	for _, words := range []string{
		"For list or west require west",
		"For list and west require coverage",
		"For list require west or west",
		"For list require west/candidate and west",
	} {
		reply, _ := y.chat(identity(words), words, "[]", shipEdit("audience", "list", words, details))
		if !strings.Contains(reply, "No change") || len(y.state("list").Audience) != 0 {
			t.Errorf("%q: %s", words, reply)
		}
	}
	const words = "For Design list require audience target west"
	const reversed = `{"members":[{"target":"list","state":"AUDIENCE_STATE_REQUIRED"}]}`
	reply, _ := y.chat("reverse", words, "[]", shipEdit("audience", "west", words, reversed))
	if !strings.Contains(reply, "No change") {
		t.Fatal(reply)
	}
	reply, _ = y.chat("require", words, "[]", shipEdit("audience", "list", words, details))
	got := y.state("list").Audience
	if !strings.Contains(reply, "Recorded") || len(got) != 1 || got[0].Members[0].Target != "west" ||
		len(y.state("west").Audience) != 0 {
		t.Fatal(reply, got)
	}
}
