package delivery

import (
	"os"
	"strings"
	"testing"
)

// signs is a project's integrator. It answers with noise first, as a tool that asks an agent for a key does.
const signs = `#!/bin/sh
set -e
echo "asking the agent" >&2
if [ "$1" = suitable ]; then
  if git cat-file commit "$2" | grep -q '^gpgsig '; then echo yes; else echo no; fi
  exit
fi
echo prepare >> AWAY/prepared
[ ! -e AWAY/key ] || { echo "the signing key is away"; exit 3; }
field() { printf %s "$proposal" | sed "s/.*\"$1\":\"\([0-9a-f]*\)\".*/\1/"; }
proposal=$2
{
  echo "tree $(field tree)"; echo "parent $(field base)"; echo "parent $(field revision)"
  echo "author Owner <owner@example.test> 1700000000 +0000"
  echo "committer Owner <owner@example.test> 1700000000 +0000"
  printf 'gpgsig -----BEGIN SSH SIGNATURE-----\n made\n -----END SSH SIGNATURE-----\n\nRelease\n'
} | git hash-object -t commit -w --stdin
`

// An accepted Candidate that cannot be published as it is gets a commit from the command of the agreed policy first. Only
// that commit is checked, reviewed and published. A signer that is away delays the work and says so once. A Candidate that
// replaces the helper does not reach it.
func TestPolicyNamesTheIntegrator(t *testing.T) {
	y := newYard(t)
	y.counted("count")
	y.write("signs", strings.ReplaceAll(signs, "AWAY", y.dir))
	y.policy["integrator"] = map[string]any{"command": []string{"./signs"}, "timeoutSeconds": 60}
	y.agree()
	replaced := "#!/bin/sh\ntouch " + y.target("intruder") + "\necho yes\n"
	plain := y.commit(y.base, map[string]string{"list": shippedList, "signs": replaced})
	y.write("../key", "")
	y.design("list", plain, nil)
	for range 3 {
		y.pass("list")
		y.pass(laneID(y.repo))
		y.Wait()
	}
	id := y.lane().Batches[0].Id
	gate := y.gate(id)
	for range 2 {
		gate.Lock()
		err := y.assemble(t.Context(), y.state(id))
		gate.Unlock()
		refusedWith(t, err, "the signing key is away")
	}
	s := y.state(id)
	if len(s.Candidates) != 0 || !strings.Contains(s.combination().Detail, "exit 3") ||
		!strings.Contains(s.combination().Detail, "the signing key is away") {
		t.Fatalf("want the integrator's own reason: %v", s.combination())
	}
	if n := y.notices(id, "combination not assembled"); n != 1 {
		t.Fatalf("the owner heard %d times what is missing", n)
	}
	refused := y.ran("prepared")
	if err := os.Remove(y.target("key")); err != nil {
		t.Fatal(err)
	}
	y.settle()
	s = y.state(id)
	if len(s.Candidates) != 1 {
		t.Fatalf("no combination was made: %v", s.combination())
	}
	k := s.Candidates[0]
	if !strings.Contains(y.git("cat-file", "commit", k.Revision), "gpgsig ") ||
		y.git("rev-parse", k.Revision+"^{tree}") != y.git("rev-parse", plain+"^{tree}") {
		t.Fatalf("want the Candidate's files in a signed commit: %v", k)
	}
	if s.release(k.Submission.Id) != nil {
		t.Fatal("the signed commit inherited the source's acceptance")
	}
	y.accept(id)
	y.settle()
	y.publish(id)
	y.settle()
	if r := y.state("list").release("list-candidate"); !r.GetReleased() || r.Revision != k.Revision {
		t.Fatalf("the signed commit did not ship: %v", r)
	}
	if exists(y.dir, "intruder") {
		t.Fatal("the Candidate's helper ran")
	}
	if y.ran("count") != 2 {
		t.Fatalf("want one check of the source and one of the signed commit, got %d", y.ran("count"))
	}
	if y.ran("prepared") != refused+1 || len(y.state("list").Reviews) != 1 || len(y.state(id).Reviews) != 1 {
		t.Fatalf("the one commit was prepared %d times, or reviewed again", y.ran("prepared")-refused)
	}
}
