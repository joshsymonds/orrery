// Package guidance selects the project instructions that travel with a Release. It compares each document on the
// integration branch with the revision being shipped, since their common base, and says which version applies and why.
// It reads Git and writes nothing. What it selects is context for a Shipper and never authority: the shipping policy,
// grants, holds and helpers are read elsewhere, from revisions that a Candidate cannot choose.
package guidance

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	// Guide is where a project keeps its delivery guide unless it says otherwise.
	Guide = ".orrery/delivery.md"
	// policy decides about publication and is never guidance, even when a guide links to it.
	policy = ".orrery/shipping.json"

	// Main is the source of a document that only the integration branch changed.
	Main = "main"
	// Branch is the source of a document that only the shipped revision changed.
	Branch = "branch"
	// Both is the source of a document on which the revisions agree.
	Both = "both"
	// Reconciled is the source of a document that the Shipper wrote.
	Reconciled = "reconciled"
	// Undecided is the source of a document that both changed, before a decision.
	Undecided = "undecided"
	// Missing is the source of a document that neither tracks.
	Missing = "missing"

	// maxText bounds the text kept for one version of a document. It is the bound of captured output.
	maxText = 64 << 10
)

// Request names what to compare. Integration is a full ref, or empty for the project's usual branch. Fallback stands
// in for a project without one.
type Request struct {
	Repository  string
	Integration string
	Shipped     string
	Fallback    string
	// Include lists instructions beside the default guide.
	Include []string
	// Decision chooses between versions, or is nil. An earlier choice stands while both versions stay what they were.
	Decision *Decision
	Earlier  []*v1.ReleaseGuidance
	// Compare only needs the identities of linked files, since it never follows their links.
	Compare bool
	// Preview includes the named guides and a bounded preview of their links.
	Preview bool
}

// Decision says which version of one document applies, Main or Branch, or replaces both with a text.
type Decision struct{ Path, Use, Text, Reason string }

type tree struct {
	revision string
	files    map[string]string
}

type selector struct {
	request Request
	main    tree
	branch  tree
	base    tree
	bodies  map[string]*v1.GuidanceText
	sizes   map[string]int
	linked  bool
	shown   int
}

// Select returns the instructions that apply now, with their texts. A project without any still gets the revisions
// that were compared.
func Select(ctx context.Context, r Request) (*v1.ReleaseGuidance, error) {
	out, err := sources(ctx, r)
	if err != nil {
		return nil, err
	}
	if refusal := r.Decision.valid(); refusal != nil {
		return nil, refusal
	}
	s := &selector{request: r, sizes: map[string]int{}, bodies: map[string]*v1.GuidanceText{}}
	for _, t := range []struct {
		into     *tree
		revision string
	}{{&s.main, out.Main}, {&s.branch, out.Shipped}, {&s.base, out.Base}} {
		t.into.revision = t.revision
		if t.revision == "" {
			continue
		}
		if t.into.files, err = workspace.TrackedSizes(ctx, r.Repository, t.revision, s.sizes); err != nil {
			return nil, errors.Join(err)
		}
	}
	for _, name := range r.Include {
		if !local(name) || name == policy {
			return nil, fmt.Errorf("%q is not a tracked instruction", name)
		}
		if name != Guide && !slices.Contains(out.Include, name) {
			out.Include = append(out.Include, name)
		}
	}
	out.Documents, err = s.documents(ctx, append([]string{Guide}, out.Include...))
	if err != nil {
		return nil, err
	}
	if made := r.Decision; made != nil && !slices.ContainsFunc(out.Documents, func(d *v1.GuidanceDocument) bool {
		return d.Path == made.Path
	}) {
		return nil, fmt.Errorf("%s is not among the selected instructions; add it first", made.Path)
	}
	return out, nil
}

func sources(ctx context.Context, r Request) (*v1.ReleaseGuidance, error) {
	out := &v1.ReleaseGuidance{Integration: r.Integration}
	var err error
	if r.Integration != "" {
		out.Main, err = workspace.Reference(ctx, r.Repository, r.Integration)
	} else {
		out.Integration, out.Main, err = workspace.Integration(ctx, r.Repository)
	}
	if err != nil {
		return nil, fmt.Errorf("read the integration branch: %w", err)
	}
	if out.Main == "" {
		if out.Main, err = workspace.Commit(ctx, r.Repository, cmp.Or(r.Fallback, "HEAD")); err != nil {
			return nil, errors.Join(err)
		}
	}
	if out.Shipped, err = workspace.Commit(ctx, r.Repository, cmp.Or(r.Shipped, out.Main)); err != nil {
		return nil, errors.Join(err)
	}
	out.Base, err = workspace.CommonBase(ctx, r.Repository, out.Main, out.Shipped)
	return out, errors.Join(err)
}

func (d *Decision) valid() error {
	if d == nil {
		return nil
	}
	if strings.TrimSpace(d.Reason) == "" {
		return fmt.Errorf("give the reason for the decision about %q", d.Path)
	}
	if (d.Text == "") == (d.Use == "") || d.Use != "" && d.Use != Main && d.Use != Branch {
		return fmt.Errorf(`decide %q with "use":"main", "use":"branch" or the reconciled "text"`, d.Path)
	}
	if len(d.Text) > maxText {
		return fmt.Errorf(
			"the reconciled text of %q is over 64 KiB; shorten it, or decide with use main or branch",
			d.Path,
		)
	}
	return nil
}

// local reports whether name is a path below the repository's root as Git spells it.
func local(name string) bool {
	return name != "." && filepath.IsLocal(name) && path.Clean(name) == name
}

// documents selects the roots and whatever they link to directly. A linked document adds no links of its own, so
// one guide cannot pull in a project's whole documentation.
func (s *selector) documents(ctx context.Context, roots []string) ([]*v1.GuidanceDocument, error) {
	var out []*v1.GuidanceDocument
	linked := map[string]string{}
	var names []string
	for _, name := range roots {
		d, err := s.root(ctx, name)
		if err != nil {
			return nil, err
		}
		if d == nil {
			continue
		}
		out = append(out, d)
		for _, target := range links(d) {
			if linked[target] == "" {
				linked[target] = name
				names = append(names, target)
			}
		}
	}
	s.linked = true
	for _, name := range names {
		if slices.Contains(roots, name) || name == policy || s.directory(name) {
			continue
		}
		d, err := s.document(ctx, name)
		if err != nil {
			return nil, err
		}
		if d == nil {
			d = missing(name)
		}
		d.LinkedFrom = linked[name]
		out = append(out, d)
	}
	return out, nil
}

// root selects the default guide, which a project can lack, or a document that somebody named.
func (s *selector) root(ctx context.Context, name string) (*v1.GuidanceDocument, error) {
	d, err := s.document(ctx, name)
	switch {
	case err != nil || d != nil || name == Guide:
		return d, err
	case !s.included(name):
		return nil, fmt.Errorf("neither the integration branch nor the shipped revision tracks %s", name)
	}
	return missing(name), nil
}

// links returns what the effective text links to, or both texts of an undecided document.
func links(d *v1.GuidanceDocument) []string {
	if d.Effective != nil {
		return Links(d.Path, d.Effective.Text)
	}
	return append(Links(d.Path, d.Main.GetText()), Links(d.Path, d.Branch.GetText())...)
}

// included reports whether an earlier selection already had the document, which can disappear later.
func (s *selector) included(name string) bool {
	return slices.ContainsFunc(s.request.Earlier, func(g *v1.ReleaseGuidance) bool {
		return slices.Contains(g.Include, name)
	})
}

func missing(name string) *v1.GuidanceDocument {
	return &v1.GuidanceDocument{Path: name, Source: Missing, Reason: "neither revision tracks it"}
}

func (s *selector) directory(name string) bool {
	return slices.ContainsFunc([]tree{s.main, s.branch}, func(t tree) bool { return t.holds(name) })
}

func (t tree) holds(dir string) bool {
	for file := range t.files {
		if strings.HasPrefix(file, dir+"/") {
			return true
		}
	}
	return false
}

// document chooses one version, or returns nil when there is none and never was one since the common base.
func (s *selector) document(ctx context.Context, name string) (*v1.GuidanceDocument, error) {
	main, branch, base := s.main.files[name], s.branch.files[name], s.base.files[name]
	if main == "" && branch == "" && base == "" {
		return nil, nil //nolint:nilnil // Absence is an answer that every caller handles.
	}
	d := &v1.GuidanceDocument{Path: name}
	if decided, err := s.choice(ctx, d, main, branch); decided || err != nil {
		return d, err
	}
	source := s.main
	switch {
	case main == branch:
		d.Source, d.Reason = Both, "both revisions agree"
	case branch == base:
		d.Source, d.Reason = Main, changed(main, base, "the integration branch")
	case main == base:
		d.Source, d.Reason = Branch, changed(branch, base, "the shipped revision")
		source = s.branch
	default:
		d.Source, d.Reason = Undecided, "both revisions changed it since their common base"
		return d, s.versions(ctx, d, main, branch)
	}
	var err error
	d.Effective, err = s.read(ctx, source, name)
	return d, err
}

func changed(blob, base, who string) string {
	switch {
	case blob == "":
		return "only " + who + " changed it, and removed it"
	case base == "":
		return "only " + who + " has it, and introduced it"
	}
	return "only " + who + " changed it since the common base"
}

// choice applies a decision made now, or an earlier one about the same two versions.
func (s *selector) choice(ctx context.Context, d *v1.GuidanceDocument, main, branch string) (bool, error) {
	if made := s.request.Decision; made != nil && made.Path == d.Path {
		if err := s.versions(ctx, d, main, branch); err != nil {
			return false, err
		}
		reason, _ := capture.Prose(made.Reason)
		d.Reason = reason
		switch made.Use {
		case Main:
			d.Source, d.Effective = Main, d.Main
		case Branch:
			d.Source, d.Effective = Branch, d.Branch
		default:
			d.Source, d.Effective = Reconciled, text("", "", made.Text)
		}
		return true, nil
	}
	prior := s.settled(d.Path, main, branch)
	if prior == nil {
		return false, nil
	}
	if err := s.versions(ctx, d, main, branch); err != nil {
		return false, err
	}
	d.Source, d.Reason, d.Effective = prior.Source, prior.Reason, prior.Effective
	switch prior.Source {
	case Main:
		d.Effective = d.Main
	case Branch:
		d.Effective = d.Branch
	}
	return true, nil
}

// settled returns the latest decision about exactly these two versions.
func (s *selector) settled(name, main, branch string) *v1.GuidanceDocument {
	for _, g := range slices.Backward(s.request.Earlier) {
		for _, d := range g.Documents {
			if d.Path == name && d.Source != Undecided && d.Main != nil && d.Branch != nil &&
				d.Main.Blob == main && d.Branch.Blob == branch {
				return d
			}
		}
	}
	return nil
}

func (s *selector) versions(ctx context.Context, d *v1.GuidanceDocument, main, branch string) error {
	d.Main, d.Branch = &v1.GuidanceText{Revision: s.main.revision}, &v1.GuidanceText{Revision: s.branch.revision}
	var err error
	if main != "" {
		if d.Main, err = s.read(ctx, s.main, d.Path); err != nil {
			return err
		}
	}
	if branch != "" {
		d.Branch, err = s.read(ctx, s.branch, d.Path)
	}
	return err
}

// read returns a version's text with credentials masked. A file that is not text keeps its identity only.
func (s *selector) read(ctx context.Context, t tree, name string) (*v1.GuidanceText, error) {
	blob := t.files[name]
	if blob == "" {
		return nil, nil //nolint:nilnil // The document was removed.
	}
	if s.linked && (s.request.Compare || s.request.Preview && s.sizes[blob] > maxText-s.shown) {
		return &v1.GuidanceText{Revision: t.revision, Blob: blob}, nil
	}
	if size := s.sizes[blob]; size > maxText {
		// A partial credential cannot be masked reliably. Point to the exact
		// source without opening an unbounded blob or exposing its prefix.
		return text(t.revision, blob, fmt.Sprintf("[cut: the file has %d bytes, all in blob %s]", size, blob)), nil
	}
	known := s.bodies[blob]
	if known == nil {
		body, err := workspace.Blob(ctx, s.request.Repository, blob)
		if err != nil {
			return nil, errors.Join(err)
		}
		known = &v1.GuidanceText{Blob: blob}
		if utf8.ValidString(body) && !strings.ContainsRune(body, 0) {
			known = text("", blob, body)
		}
		s.bodies[blob] = known
	}
	s.shown += len(known.Text)
	if s.linked && s.request.Preview && s.shown > maxText {
		return &v1.GuidanceText{Revision: t.revision, Blob: blob}, nil
	}
	return &v1.GuidanceText{Revision: t.revision, Blob: blob, Digest: known.Digest, Text: known.Text}, nil
}

// text masks a version's credentials and bounds it. The bound applies after masking, so a credential cannot survive
// by being cut in half.
func text(revision, blob, body string) *v1.GuidanceText {
	body, _ = capture.Prose(body)
	if body == "" {
		return &v1.GuidanceText{Revision: revision, Blob: blob}
	}
	body = cut(body, blob)
	sum := sha256.Sum256([]byte(body))
	return &v1.GuidanceText{Revision: revision, Blob: blob, Digest: "sha256:" + hex.EncodeToString(sum[:]), Text: body}
}

// cut keeps the start of a text that is over maxText, and says where it stops and which blob holds the rest. Each
// version of a document is stored and returned whole otherwise, so a large generated file would fill both.
func cut(body, blob string) string {
	if len(body) <= maxText {
		return body
	}
	note := fmt.Sprintf("\n[cut: the file has %d bytes, all in blob %s; this text stops here]\n", len(body), blob)
	keep := maxText - len(note)
	for keep > 0 && !utf8.RuneStart(body[keep]) {
		keep--
	}
	return body[:keep] + note
}

// Changed returns the paths whose instructions differ between two selections. Moving to another commit, or adding a
// file that no instruction names, changes nothing.
func Changed(before, after *v1.ReleaseGuidance) []string {
	was := map[string]*v1.GuidanceDocument{}
	for _, d := range before.GetDocuments() {
		was[d.Path] = d
	}
	var out []string
	for _, d := range after.GetDocuments() {
		if prior := was[d.Path]; prior == nil || !same(prior, d) {
			out = append(out, d.Path)
		}
		delete(was, d.Path)
	}
	for _, d := range before.GetDocuments() {
		if was[d.Path] != nil {
			out = append(out, d.Path)
		}
	}
	return out
}

func same(a, b *v1.GuidanceDocument) bool {
	if a.Effective.GetBlob() != b.Effective.GetBlob() ||
		a.Effective.GetBlob() == "" && a.Effective.GetDigest() != b.Effective.GetDigest() {
		return false
	}
	if (a.Source == Undecided) != (b.Source == Undecided) || (a.Source == Missing) != (b.Source == Missing) {
		return false
	}
	return a.Source != Undecided || a.Main.GetBlob() == b.Main.GetBlob() && a.Branch.GetBlob() == b.Branch.GetBlob()
}
