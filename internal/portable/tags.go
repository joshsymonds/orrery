package portable

import (
	"bytes"
	"context"
)

// RefreshTags adds tags reachable from revision to a verified Copy before
// handing it to another reader or writer. Retaining a contribution in the
// opposite direction must never install a worker's tags in the owner's repo.
func RefreshTags(ctx context.Context, from, to Location, revision string) error {
	// The usual handoff needs only two small digests, even for large histories.
	const digest = rootCheck + `
 head=$1
 refs=$(` + tagRefs + `)
 if test -n "$refs"; then printf '%s\n' "$refs" | git hash-object --stdin; fi
`
	want, err := from.run(ctx, nil, digest, revision)
	if err != nil || len(want) == 0 {
		return err
	}
	got, err := to.run(ctx, nil, digest, revision)
	if err != nil || bytes.Equal(got, want) {
		return err
	}

	source := scratch(from)
	snap, err := source.capture(ctx, revision, true)
	if err != nil {
		return err
	}
	defer source.discard(ctx)
	if snap.tags == "-" {
		return nil
	}
	if failure := transfer(ctx, source, scratch(to), snap, false); failure != nil {
		return failure
	}
	_, err = to.run(ctx, nil, locate+addTags, scratch(to).name, snap.head, snap.tags)
	return err
}

// Subtract exact name/object pairs. A different object under the same name
// fails the entire create transaction. Only the source manifest authorizes
// cleanup, so unrelated destination refs still preserve the checkout.
const addTags = `
 mkdir -m 700 "$tmp"
 trap 'rm -r -- "$tmp"' EXIT
 export LC_ALL=C
 head=$1
 ` + tagRefs + ` > "$tmp/current"
 git cat-file blob "$2" > "$tmp/tags"
 comm -23 "$tmp/tags" "$tmp/current" > "$tmp/missing"
 git update-ref --no-deref --stdin < "$tmp/missing"
 mv -fT -- "$tmp/tags" .git/orrery-tags
`
