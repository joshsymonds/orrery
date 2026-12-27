#!/usr/bin/env bash
#
# Reports the hosted CI result of the checked-out revision, once it has one. Orrery's shipping policy
# (.orrery/shipping.json) runs it beside a rollout, which does not wait for it. It only reads from GitHub.
#
# The check can start before the commit is pushed, so it looks for a run for HOSTED_CI_WAIT seconds, 1800 by default.
# A read from GitHub that fails is retried. Only a run that finished without success exits 1. A revision that GitHub
# never answers about within the wait has no result, which is not a failure.
#
# Usage: scripts/hosted-ci.sh   (exits 0 when CI passed, 1 when it did not, 75 when there is no result to report)

set -euo pipefail

# no_result reports that nothing is known about the revision. It is not a failure.
no_result() {
    echo "hosted-ci: $1. Run this script again later." >&2
    exit 75
}

revision=$(git rev-parse HEAD)
limit=${HOSTED_CI_WAIT:-1800}
deadline=$((SECONDS + limit))
while true; do
    run=$(gh run list --workflow ci.yml --commit "$revision" --limit 1 --json databaseId --jq '.[0].databaseId // empty') || run=""
    [ -z "$run" ] || break
    if [ "$SECONDS" -ge "$deadline" ]; then
        no_result "no run of ci.yml for $revision was found; push the commit, then run this script on it"
    fi
    sleep "${HOSTED_CI_POLL:-30}"
done

# A run that is still going is waited for, however long it takes. Its watch may fail, so the status is read again
# after every watch. The wait ends only when GitHub has not answered about the run for the whole limit.
answered=$SECONDS
while true; do
    if status=$(gh run view "$run" --json status --jq .status); then
        answered=$SECONDS
        if [ "$status" = completed ]; then break; fi
    elif [ $((SECONDS - answered)) -ge "$limit" ]; then
        no_result "GitHub did not answer about run $run for $limit seconds"
    fi
    gh run watch "$run" --interval 60 --exit-status >/dev/null || true
    sleep "${HOSTED_CI_POLL:-30}"
done

# The conclusion alone decides the result. The watch's exit status does not, because a read error ends it too.
while ! report=$(gh run view "$run" --json conclusion,url,jobs \
    --jq '"\(.conclusion) \(.url)", (.jobs[] | select(.conclusion != "success") | "\(.name): \(.conclusion)")'); do
    if [ $((SECONDS - answered)) -ge "$limit" ]; then
        no_result "GitHub did not report run $run for $limit seconds"
    fi
    sleep "${HOSTED_CI_POLL:-30}"
done
printf '%s\n' "$report"
conclusion=${report%% *}
if [ "$conclusion" = success ]; then exit 0; fi
exit 1
