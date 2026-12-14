# Reduced Go portion of check/check-changed. selector is taken from the
# verified baseline. Print a plan so the parent can measure every start.
set -euo pipefail
case "$1" in
full)
    printf '%s\n' 'lint ./...' 'test ./...'
    ;;
changed)
    shift
    source "$REPLAY_SELECTOR"
    if [[ -n "$pkgs" ]]; then
        printf 'lint %s\ntest %s\n' "$pkgs" "$pkgs"
    fi
    for scan in $scan_runs; do
        printf 'test %s -run %s\n' "${scan%|*}" "${scan#*|}"
    done
    ;;
*) exit 2 ;;
esac
