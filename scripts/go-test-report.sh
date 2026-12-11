#!/usr/bin/env bash
#
# Reads a go test -json stream on stdin, appends every line of it to the report file its argument names, and prints the
# console text go test prints without -json, rebuilt from the stream's events. Packages print in the order they start,
# as go test prints them: a package's text is printed once it ends and every package that started before it has. A
# package's text is its ok, FAIL and no-test-files lines when it passes or fails, and for a failing package also the
# output of each failing test: the test's header, its output and its failing subtests, each subtest's header before its
# output, indented as go test indents them. Under -cover, a package with no test files has a tab-led line of its own,
# with its package name and coverage, which prints too. Build errors print as the build fails. A passing test's output
# is dropped, as go test drops it without -v. A line that is not JSON is printed as it is.
#
# It exits with the status of the pipeline it is in, so a caller that sets pipefail keeps go test's status:
#
#   go test -json ... | scripts/go-test-report.sh REPORT
#
# The caller creates REPORT's directory and empties the file once, before its first go test; each go test appends.
set -euo pipefail

if [ "$#" -ne 1 ] || [ -z "$1" ]; then
    echo "usage: go test -json ... | scripts/go-test-report.sh REPORT" >&2
    exit 2
fi

# The jq program keeps its buffers flat: an append is an index assignment, and the keys an event is filed under (K, its
# package; T, its top-level test) are set once when the event is read. jq copies a buffer that a binding such as
# `expr as $x` still references, so the program has no such binding in an update, which would make a run quadratic.
# shellcheck disable=SC2016 # the program is single-quoted on purpose: its $ names are jq's, not the shell's
filter='
def top: split("/") | .[0];
def depth: (split("/") | length) - 1;
def spaces($n): [range(0; $n) | " "] | join("");
def pkgof: (.Package // ((.ImportPath // "") | split(" ") | .[0]));
def enrich: . + {K: pkgof, T: ((.Test // "") | top)};
def is_header: (.Test as $x | .Output | startswith("--- FAIL: " + $x + " "));
def indented: spaces(4 * (.Test | depth)) + .Output;
def kept_pkg($action):
  .Output != "PASS\n" and ($action == "fail" or (.K as $k | .Output | startswith("ok  \t") or startswith("?   \t") or startswith("\t" + $k + "\t")));
def block($events; $t; $headers):
  reduce $events[] as $e ({seen: {}, lines: [$headers[$t] // ""]};
      (if .seen[$e.Test] then .
       else .seen[$e.Test] = true
         | if $e.Test == $t then . else .lines[(.lines | length)] = ($headers[$e.Test] // "") end
       end)
      | if ($e | is_header) then . else .lines[(.lines | length)] = ($e | indented) end)
  | .lines | join("");
def render($p; $action):
  ($p.buf // []) as $buf
  | ($p.fails // []) as $fails
  | ($p.isfail // {}) as $isfail
  | reduce ($buf[]
      | select(.Test != null and $isfail[.Test] == true
          and (.Output | startswith("=== ") | not)
          and (.Output | startswith("--- PASS") | not)
          and (.Output | startswith("--- SKIP") | not))) as $e
      ({byTop: {}, headers: {}};
       (if ($e | is_header) then .headers[$e.Test] = ($e | indented) else . end)
       | .byTop[$e.T][(.byTop[$e.T] | length)] = $e)
    as $grouped
  | (reduce $fails[] as $f ({seen: {}, tops: []};
       if .seen[($f | top)] then . else .seen[($f | top)] = true | .tops[(.tops | length)] = ($f | top) end)
     | .tops) as $tops
  | ([ $tops[] as $t | block($grouped.byTop[$t] // []; $t; $grouped.headers) ]
     + [ $buf[] | select(.Test == null and kept_pkg($action)) | .Output ])
  | join("");
def flush:
  .order[0] as $k
  | if $k != null and (.done | has($k)) then
      (.out += .done[$k]) | (.done |= del(.[$k])) | (.order |= .[1:]) | flush
    else . end;
foreach ((inputs | . as $line | (try fromjson catch {Action: "raw", Output: ($line + "\n")}) | enrich),
         {Action: "eof", K: "", T: ""}) as $e (
  {order: [], pkgs: {}, done: {}, failed: false, out: ""};
  .out = ""
  | if $e.Action == "raw" or $e.Action == "build-output" then .out = $e.Output
    elif $e.Action == "eof" then .out = (if .failed then "FAIL\n" else "" end)
    elif $e.Action == "start" then
      (if any(.order[]; . == $e.K) then . else .order[(.order | length)] = $e.K end)
    elif $e.Action == "output" then
      .pkgs[$e.K].buf[(.pkgs[$e.K].buf | length)] = $e
    elif $e.Action == "pass" or $e.Action == "fail" or $e.Action == "skip" then
      if $e.Test == null then
        (if any(.order[]; . == $e.K) then . else .order[(.order | length)] = $e.K end)
        | .done[$e.K] = render(.pkgs[$e.K] // {}; $e.Action)
        | del(.pkgs[$e.K])
        | .failed = (.failed or $e.Action == "fail")
        | flush
      elif $e.Action == "fail" then
        .pkgs[$e.K].fails[(.pkgs[$e.K].fails | length)] = $e.Test
        | .pkgs[$e.K].isfail[$e.Test] = true
      else . end
    else . end;
  .out
)
'

tee -a -- "$1" | jq -nRj --unbuffered "$filter"
