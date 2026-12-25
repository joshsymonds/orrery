package portable

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Leave room for the protobuf envelope and relay framing in both directions.
// Each chunk is independently addressed so a replay cannot append bytes twice.
const chunkBytes = 512 << 10

const complete = `
 complete() {
   git cat-file -e "$1^{commit}" 2>/dev/null &&
   git rev-list --objects --no-object-names --missing=error "$1" >/dev/null 2>&1
 }
`

// commonBase looks for the exact commit or a shared ancestor on the receiving
// host. A clone at the old path is only a hint. Even the probe goes through
// the receiving host's own root checks.
func commonBase(ctx context.Context, source area, seed Location, head string) string {
	out, err := seed.run(ctx, nil, rootCheck+complete+`
 if complete "$1"; then echo "$1"; else git rev-parse --verify HEAD; fi`, head)
	if err != nil {
		return ""
	}
	tip := strings.TrimSpace(string(out))
	if tip == head {
		return head
	}
	out, err = source.run(ctx, nil, `git merge-base "$1" "$2"`, head, tip)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func transfer(ctx context.Context, source, target area, s snapshot, fresh bool) error {
	seed := target.Location
	if fresh {
		seed.Dir = source.Dir
	}
	base := commonBase(ctx, source, seed, s.head)
	if _, err := target.run(ctx, nil, rootCheck+locate+`mkdir -m 700 "$tmp"`, target.name); err != nil {
		return err
	}
	defer target.discard(ctx)
	if base != "" {
		if _, err := target.run(
			ctx,
			nil,
			locate+complete+seedBase,
			target.name,
			base,
			seed.Dir,
			strconv.FormatBool(fresh),
		); err != nil {
			base = ""
		}
	}
	if base == s.head && s.index == s.work && s.tags == "-" {
		tree, err := target.run(ctx, nil, `git rev-parse "$1^{tree}"`, base)
		if err != nil {
			return err
		}
		if strings.TrimSpace(string(tree)) == s.index {
			return nil
		}
	}
	raw, err := source.run(ctx, nil, locate+objects+pack, source.name, s.head, s.index, s.work, base, s.tags)
	if err != nil {
		return err
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || size <= 0 {
		return fmt.Errorf("portable: invalid pack size %q", raw)
	}
	return relay(ctx, source, target, size)
}

// Stream only a shared ancestor from a local seed. No alternates, shared
// hardlinks, remote configuration or references survive in the destination.
const seedBase = `
 if ! complete "$1"; then
   test "$3" = true || fail "incomplete target base"
   echo "$1" | git -C "$2" pack-objects --stdout --revs > "$tmp/seed"
   git index-pack --stdin < "$tmp/seed" >/dev/null
   complete "$1" || fail "incomplete local base"
 fi
`

const pack = `
 # Include the tag objects themselves, even when a local seed supplies
 # every commit. Walking only HEAD would lose annotations and signatures.
 echo "$1" > "$tmp/revs"
 if test "$5" != -; then
   echo "$5" >> "$tmp/revs"
   cut -d ' ' -f 3 "$tmp/tags" >> "$tmp/revs"
 fi
 if test -z "$4"; then
   printf '%s\n' "$2" "$3" >> "$tmp/revs"
   git pack-objects --stdout --revs < "$tmp/revs" > "$tmp/pack"
 else
   # A negative commit excludes ancestors in the commit walk, but Git
   # still walks explicit tree arguments in full. Subtract the HEAD tree
   # locally so dirty files cannot cause a second copy of the checkout.
   export LC_ALL=C
   echo "^$4" >> "$tmp/revs"
   git rev-list --objects --no-object-names --stdin < "$tmp/revs" > "$tmp/send"
   git rev-list --objects --no-object-names "$1^{tree}" > "$tmp/head"
   git rev-list --objects --no-object-names "$2" "$3" > "$tmp/dirty"
   sort -u -o "$tmp/head" "$tmp/head"
   sort -u -o "$tmp/dirty" "$tmp/dirty"
   comm -23 "$tmp/dirty" "$tmp/head" >> "$tmp/send"
   git pack-objects --stdout < "$tmp/send" > "$tmp/pack"
 fi
 wc -c < "$tmp/pack"
`

func relay(ctx context.Context, source, target area, size int64) error {
	block := strconv.Itoa(chunkBytes)
	for offset := int64(0); offset < size; offset += chunkBytes {
		n := strconv.FormatInt(offset/chunkBytes, 10)
		data, err := source.run(ctx, nil, locate+`dd if="$tmp/pack" bs="$1" skip="$2" count=1`, source.name, block, n)
		if err != nil {
			return err
		}
		if int64(len(data)) != min(size-offset, chunkBytes) {
			return fmt.Errorf("portable: short pack block at %d", offset)
		}
		if _, err = target.run(
			ctx,
			data,
			locate+`dd of="$tmp/pack" bs="$1" seek="$2" conv=notrunc`,
			target.name,
			block,
			n,
		); err != nil {
			return err
		}
	}
	_, err := target.run(ctx, nil, locate+`git index-pack --stdin < "$tmp/pack"`, target.name)
	return err
}
