package portable

import (
	"context"
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"
)

// A private directory in Git metadata keeps intermediate indexes and packs
// out of both the user's checkout and any other concurrent transfer.
type area struct {
	Location
	name string
}

func scratch(repo Location) area {
	return area{Location: repo, name: "orrery-" + rand.Text()}
}

const rootCheck = `
 test -z "$(git rev-parse --show-prefix)" || fail "expected repository root"
 test "$(git rev-parse --is-shallow-repository)" = false || fail "shallow repositories are unsupported"
`

const locate = `
 tmp="$(git rev-parse --absolute-git-dir)/$1"
 shift
`

func (a area) discard(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	// A disconnected node must never hold cancellation open for cleanup.
	if _, err := a.run(ctx, nil, locate+`rm -r -- "$tmp"`, a.name); err != nil {
		return
	}
}

func (a area) capture(ctx context.Context, revision string, includeTags bool) (snapshot, error) {
	raw, err := a.run(ctx, nil, rootCheck+locate+capture, a.name, revision, strconv.FormatBool(includeTags))
	if err != nil {
		return snapshot{}, err
	}
	ids := strings.Fields(string(raw))
	const snapshotFields = 4
	if len(ids) != snapshotFields {
		a.discard(ctx)
		return snapshot{}, fmt.Errorf("portable: invalid snapshot %q", raw)
	}
	return snapshot{head: ids[0], index: ids[1], work: ids[2], tags: ids[3]}, nil
}

// Use an alternate object directory and private index. Even write-tree and
// add -A leave the user's object database, index, refs and files untouched.
const objects = `
 export GIT_ALTERNATE_OBJECT_DIRECTORIES="$(git rev-parse --path-format=absolute --git-path objects)"
 export GIT_OBJECT_DIRECTORY="$tmp/objects"
`

// checkAttributes rejects external drivers before any clean or smudge
// operation. Attribute triples are NUL-delimited even for unusual paths.
const checkAttributes = `
 git check-attr -z --stdin filter working-tree-encoding ident < "$tmp/paths" > "$tmp/attrs"
 awk -v RS='\0' 'NR%3==0 && $0!="unspecified" && $0!="unset" { exit 1 }' "$tmp/attrs" ||
   fail "unsupported Git filter, encoding or ident attribute"
`

const tagRefs = `git for-each-ref --sort=refname --merged="$head" --format='create %(refname) %(objectname)' refs/tags`

const capture = `
 head=$(git rev-parse --verify --end-of-options "${1:-HEAD}^{commit}")
 test -z "$1" || test "$head" = "$1" || fail "expected full commit ID"
 mkdir -m 700 "$tmp"
 trap 'rm -r -- "$tmp"' EXIT
 mkdir "$tmp/objects"
 if test -n "$1"; then
   index=$(git rev-parse "$head^{tree}")
   work=$index
 else
   test "$(git rev-parse --is-inside-work-tree)" = true || fail "expected a working tree"
   for op in MERGE_HEAD CHERRY_PICK_HEAD REVERT_HEAD rebase-merge rebase-apply sequencer; do
     test ! -e "$(git rev-parse --git-path "$op")" || fail "unfinished Git operation: $op"
   done
   git ls-files -v > "$tmp/flags"
   if grep -qv '^H ' "$tmp/flags"; then fail "unsupported index flags or conflicts"; fi
   git ls-files -z --cached --others --exclude-standard > "$tmp/paths"
` + checkAttributes + `
   git diff --cached --raw --ita-visible-in-index > "$tmp/visible"
   git diff --cached --raw --ita-invisible-in-index > "$tmp/invisible"
   cmp -s "$tmp/visible" "$tmp/invisible" || fail "intent-to-add is unsupported"
   original=$(git rev-parse --git-path index)
   export GIT_INDEX_FILE="$tmp/index"
   if test -f "$original"; then cp "$original" "$GIT_INDEX_FILE"; fi
` + objects + `
   index=$(git write-tree)
   # A copied index loses Git’s racy timestamp protection. Rebuild it
   # from the staged tree so add reads even same-size, same-tick edits.
   rm -f "$GIT_INDEX_FILE"
   git read-tree "$index"
   git -c core.safecrlf=true add -A -- . >&2
   work=$(git write-tree)
 fi
 for tree in "$head" "$index" "$work"; do
   git ls-tree -r "$tree" > "$tmp/entries"
   if grep -q '^160000 ' "$tmp/entries"; then fail "submodules and nested repositories are unsupported"; fi
 done
 # Snapshot tag names and their original object IDs together. Keep the
 # manifest in the private object directory, even for a clean revision.
 tags=-
 if test "$2" = true; then
   ` + tagRefs + ` > "$tmp/tags"
   if test -s "$tmp/tags"; then
     tags=$(GIT_OBJECT_DIRECTORY="$tmp/objects" git hash-object -w "$tmp/tags")
   fi
 fi
 echo "$head $index $work $tags"
 trap - EXIT
`
