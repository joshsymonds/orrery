package publication

import (
	"strings"
	"testing"
)

func TestInstalledPath(t *testing.T) {
	p := newProject(t)
	target := p.published(t, "#!/bin/sh\necho \"$0\"\n")
	got, err := target.Capture(t.Context(), []string{target.Destination})
	if err != nil || strings.TrimSpace(got.Text) != target.Destination {
		t.Fatalf("installed program saw %q, want %s, error %v", got.Text, target.Destination, err)
	}
}

func TestInstalledChangedDuringObservation(t *testing.T) {
	p := newProject(t)
	target := p.published(t, "#!/bin/sh\necho result\nrm ./list\n")
	got, err := target.Capture(t.Context(), []string{target.Destination})
	if err == nil || got.Text != "result\n" {
		t.Fatalf("lost the output or attributed it to an unverified revision: %+v, %v", got, err)
	}
}
