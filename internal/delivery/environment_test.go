package delivery

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Exercise source discovery and real workspace preparation without launching sessions.
func activationSource(t *testing.T) (*yard, *state) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	y := &yard{t: t, dir: t.TempDir(), repo: t.TempDir()}
	y.Controller = New(nil, nil, y.dir, "local", slog.New(slog.DiscardHandler), nil)
	y.git("init", "-q", "-b", "main")
	y.git("config", "user.name", "Example")
	y.git("config", "user.email", "author@example.test")
	y.write("activate", "first")
	y.write("lock", "one")
	y.write(".gitignore", "prepared\n")
	y.write("recipe", `{"activate":"host","inputs":["lock","activate"],
		"dependencies":[{"prepare":["sh","-ec","test -n \"$TEST_VALUE\" && mkdir prepared"],"outputs":["prepared"]}]}`)
	y.agree()
	s := y.environmentDesign("first", y.base)
	y.approveInputs(s, &v1.ProjectRecipe{
		Recipe: "recipe", Export: []string{"TEST_VALUE"}, Bindings: map[string]string{"TEST_VALUE": "example-private"},
	})
	return y, s
}

func (y *yard) environmentDesign(id, base string) *state {
	d := &v1.Design{Generation: 1, Execution: active, Agreements: []*v1.AgreeRequest{
		{DesignId: id, AuthorizeWork: true, Repository: y.repo, Base: base},
	}}
	s := &state{id: id, Design: d, record: &v1.DeliveryRecord{Design: d}}
	y.discover(y.t.Context(), s)
	return s
}

func environmentControl(r *v1.ProjectRecipe) *v1.ControlRequest {
	return &v1.ControlRequest{Action: &v1.ControlRequest_Environment{Environment: r}}
}

func (y *yard) approveInputs(s *state, r *v1.ProjectRecipe) {
	y.t.Helper()
	if err := y.controlCommands(y.t.Context(), s, environmentControl(r)); err != nil {
		y.t.Fatal(err)
	}
	y.publishSource(y.t.Context(), s)
}

func (y *yard) prepareInputs(s *state, revision string) *receipt {
	j := job{
		Root: y.root, Repo: y.repo, Dir: filepath.Join(y.t.TempDir(), "workspace"), Prepare: true,
		Attempt: &v1.CommandAttempt{
			Host: y.host, Origin: prepareRole, Execution: "prepare",
			Manifest: &v1.InputManifest{Environment: s.Environment.Version, Revision: revision},
		},
	}
	return j.execute(y.t.Context(), y.intervals)
}

func TestReleaseInputs(t *testing.T) {
	y, s := activationSource(t)
	shipped := y.commit(y.base, map[string]string{"activate": "second", "lock": "two"})
	next := y.commit(shipped, map[string]string{"notes": "documentation"})
	mix := y.commit(shipped, map[string]string{"lock": "one"})
	expanded := y.commit(shipped, map[string]string{"recipe": `{"activate":"host","export":["EXTRA"]}`})
	release := &v1.Release{Candidate: "combined", Revision: shipped}
	s.Candidates = []*v1.Candidate{{Submission: &v1.Submission{Id: "combined"}, Revision: mix}}
	s.Releases = []*v1.Release{release}
	approve := &v1.ProjectRecipe{Activate: "reuse-release", ApprovedRevision: shipped}
	refuse := func(r *v1.ProjectRecipe) {
		t.Helper()
		if y.controlCommands(t.Context(), s, environmentControl(r)) == nil {
			t.Fatalf("accepted %v", r)
		}
	}
	refuse(approve)
	release.Released = true
	_, deniedErr := y.Control(t.Context(), connect.NewRequest(environmentControl(approve)))
	if connect.CodeOf(deniedErr) != connect.CodePermissionDenied {
		t.Fatal("accepted a request without an authenticated owner", deniedErr)
	}
	if r := y.prepareInputs(s, next); r.Missing == "" || len(r.Setup) != 0 {
		t.Fatal("publication alone granted trust")
	}
	for _, rev := range []string{"", "HEAD", next, mix} {
		refuse(&v1.ProjectRecipe{Activate: approve.Activate, ApprovedRevision: rev})
	}
	release.Revision = expanded
	refuse(&v1.ProjectRecipe{Activate: approve.Activate, ApprovedRevision: expanded})
	release.Revision = shipped
	other := t.TempDir()
	y.git("worktree", "add", "-q", "--detach", other, shipped)
	s.agreement().Repository = other
	refuse(approve)
	s.agreement().Repository = y.repo
	refuse(&v1.ProjectRecipe{Activate: approve.Activate, ApprovedRevision: shipped, BindingHosts: []string{"another"}})
	s.Delivered = &v1.Fulfillment{}
	before := proto.CloneOf(s.Design)
	if !s.afterClosure(environmentControl(approve)) || s.afterClosure(environmentControl(s.Environment.Recipe)) {
		t.Error("only Release reuse should remain available after Delivered")
	}
	y.write("recipe", "unapproved local edit")
	y.approveInputs(s, approve)
	if !proto.Equal(s.Design, before) {
		t.Fatal("changed the Delivered Design")
	}
	y.Controller = New(nil, nil, y.dir, "local", y.log, nil)
	d := y.environmentDesign("next", next)
	if r := y.prepareInputs(d, next); r.Result.ExitCode != 0 || len(r.Setup) != 1 {
		t.Fatal(r.Limit)
	}
	var p profile
	if err := readPrivate(profilePath(y.root, d.Environment.Version), &p); err != nil ||
		p.Values["TEST_VALUE"] != "example-private" || strings.Contains(d.Design.String(), "example-private") {
		t.Fatal("lost or exposed private binding", err)
	}
	if r := y.prepareInputs(d, y.base); r.Result.ExitCode != 0 {
		t.Fatal("lost base comparison", r.Limit)
	}
	refuse(approve) // The original Design can no longer replace the newer source default.
	if r := y.prepareInputs(d, mix); !strings.Contains(r.Missing, "lock") || len(r.Setup) != 0 {
		t.Fatal("combined parts of separate grants")
	}
}

func TestActivationNotice(t *testing.T) {
	y, s := activationSource(t)
	target := y.commit(y.base, map[string]string{"activate": "candidate", "lock": "two"})
	s.Notices = nil // Discard the acknowledged notice from initial source setup.
	for _, name := range []string{"render", "layout"} {
		ch := &v1.Change{Commission: &v1.Commission{Id: name}, Generation: 1, Revision: target}
		s.Changes = append(s.Changes, ch)
		s.assign(ch, "correction")
	}
	r := y.prepareInputs(s, target)
	if r.Missing == "" || len(r.Setup) != 0 {
		t.Fatal("ran with unapproved inputs", r)
	}
	for _, i := range s.Invocations {
		a := &v1.CommandAttempt{
			Id: "prepare/" + i.Id, Actor: i.Id, Subject: i.Subject, Manifest: r.Manifest, Started: 1, Ended: 2,
		}
		s.Attempts = append(s.Attempts, a)
		y.prepared(s, a, r)
	}
	if len(s.Notices) != 1 || s.Notices[0].Recipient != owner || !s.blockedRevision(target) {
		t.Fatal(s.Notices)
	}
	for _, detail := range []string{"activate", "lock", "render", "layout", y.base, target, "approvedRevision"} {
		if !strings.Contains(s.Notices[0].Cause, detail) {
			t.Errorf("missing %q in %s", detail, s.Notices[0].Cause)
		}
	}
	prior := proto.CloneOf(s.Design)
	y.Controller = New(nil, nil, y.dir, "local", y.log, nil)
	raw, err := proto.Marshal(s.record)
	if err != nil {
		t.Fatal(err)
	}
	s.record = &v1.DeliveryRecord{}
	if err = proto.Unmarshal(raw, s.record); err != nil {
		t.Fatal(err)
	}
	s.Design = s.record.Design
	if !s.blockedRevision(target) || y.startQueued(t.Context(), s, s.Invocations[0]) != nil {
		t.Fatal("lost prerequisite on restart")
	}
	y.approveInputs(s, &v1.ProjectRecipe{
		Recipe:           "recipe",
		ApprovedRevision: target,
		Export:           []string{"TEST_VALUE"},
		Bindings:         map[string]string{"TEST_VALUE": "example-private"},
	})
	if s.blockedRevision(target) || !s.Notices[0].Acknowledged || len(s.Notices) != 1 ||
		!proto.Equal(&v1.Design{Invocations: s.Invocations, Attempts: s.Attempts},
			&v1.Design{Invocations: prior.Invocations, Attempts: prior.Attempts}) {
		t.Fatal("approval lost or duplicated queued work or receipts")
	}
	for _, i := range s.Invocations {
		if !s.authorized(i) || i.State != queued {
			t.Fatal("lost queued Engineer", i)
		}
		result := y.prepareInputs(s, i.Base)
		if result.Result.ExitCode != 0 || len(result.Setup) != 1 {
			t.Fatal(result.Limit)
		}
		a := &v1.CommandAttempt{Id: "resume/" + i.Id, Actor: i.Id, Origin: prepareRole, Host: y.host,
			Ended: result.Ended, Manifest: result.Manifest, Status: &v1.ExecutionStatus{Phase: passed}}
		s.Attempts = append(s.Attempts, a)
		y.prepared(s, a, result)
		if ok, failure := y.roleReady(t.Context(), s, i); failure != nil || !ok {
			t.Fatal("prepared workspace not reused", failure)
		}
	}
}

func TestRepeatedSourceApproval(t *testing.T) {
	y, first := activationSource(t)
	second := y.environmentDesign("second", y.base)
	approve := func(value string) {
		y.approveInputs(
			second,
			&v1.ProjectRecipe{
				Recipe:   "recipe",
				Export:   []string{"TEST_VALUE"},
				Bindings: map[string]string{"TEST_VALUE": value},
			},
		)
	}
	approve("example-private")
	if _, err := y.currentProfile(t.Context(), first); err != nil {
		t.Fatalf("identical approval displaced the first Design: %v", err)
	}
	approve("another-private")
	if _, err := y.currentProfile(t.Context(), first); err == nil {
		t.Fatal("different binding preserved a stale grant")
	}
	approve("example-private")
	if _, err := y.currentProfile(t.Context(), first); err == nil {
		t.Fatal("restoring a value revived a superseded grant")
	}
}
