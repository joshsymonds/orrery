#!/usr/bin/env bash
#
# Reports the hosted CI result of the checked-out revision, once it has one. Orrery's shipping policy
# (.orrery/shipping.json) runs it beside a rollout, which does not wait for it. It only reads from GitHub.
#
# Usage: scripts/hosted-ci.sh   (exits 0 when CI passed, 1 when it did not, 75 when there is no run to follow)

set -euo pipefail

revision=$(git rev-parse HEAD)
run=$(gh run list --workflow ci.yml --commit "$revision" --limit 1 --json databaseId --jq '.[0].databaseId // empty')
if [ -z "$run" ]; then
    echo "hosted-ci: no run of ci.yml for $revision. Push the commit, then retry this check." >&2
    exit 75
fi
result=0
gh run watch "$run" --interval 60 --exit-status >/dev/null || result=1
gh run view "$run" --json conclusion,url,jobs \
    --jq '"\(.conclusion) \(.url)", (.jobs[] | select(.conclusion != "success") | "\(.name): \(.conclusion)")'
exit "$result"
