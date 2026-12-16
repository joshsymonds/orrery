package fleettransport

import (
	"slices"
	"strings"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// reviewedSourceOf is the reviewed representation of the authenticated code
// tree that this build resolved. Only regular files qualify: a mode outside the
// two canonical regular modes refuses the whole reviewed source.
func reviewedSourceOf(manifest *wire.Manifest) (ReviewedSource, error) {
	source := ReviewedSource{Revision: manifest.GetPins().GetCodeRevision().GetCommit()}
	for _, file := range manifest.GetCode() {
		if mode := file.GetMode(); mode != regularMode && mode != executableMode {
			return ReviewedSource{}, errSource
		}
		source.Files = append(source.Files, ReviewedFile{
			Path:      file.GetPath(),
			Mode:      file.GetMode() & 0o777,
			SHA256:    file.GetContent().GetSha256(),
			SizeBytes: file.GetContent().GetSizeBytes(),
		})
	}
	slices.SortFunc(source.Files, func(a, b ReviewedFile) int { return strings.Compare(a.Path, b.Path) })
	if source.validate() != nil {
		return ReviewedSource{}, errSource
	}
	return source, nil
}

// reviewedGrant checks an approved binding against this grant, its fence and the
// independently derived permission. Ordinary work passes untouched. Reviewed work
// with no permission, or one for different material, is refused before any
// source object is read.
func reviewedGrant(exec Execution, access Access, fence *wire.Fence) error {
	if exec.Reviewed == nil {
		return nil
	}
	return exec.Reviewed.Authorize(exec.Grant, fence, access.Reviewed)
}

// attachReviewed sets the manifest's descriptor to the exact exchange of an
// approved binding, but only when that binding names the authenticated code
// tree this build resolved, file for file. Ordinary work carries no descriptor.
func attachReviewed(manifest *wire.Manifest, binding *ReviewedBinding) error {
	if binding == nil {
		return nil
	}
	derived, err := reviewedSourceOf(manifest)
	if err != nil || derived.Revision != binding.Source.Revision || !slices.Equal(derived.Files, binding.Source.Files) {
		return errSource
	}
	exchange, _, err := binding.Encoded()
	if err != nil {
		return errSource
	}
	manifest.Reviewed = exchange
	return nil
}
