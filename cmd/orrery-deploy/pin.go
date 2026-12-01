package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// The files of a flake a pin reads and commits.
const (
	flakeNix  = "flake.nix"
	flakeLock = "flake.lock"
)

// tagSlot is the placeholder a pin's url holds where the tag goes.
const tagSlot = "{tag}"

// The flags of `orrery-deploy pin`.
const (
	flagCandidate = "candidate"
	flagBranch    = "branch"
	flagPrefix    = "prefix"
	flagFlake     = "flake"
	flagInput     = "input"
	flagURL       = "url"
)

// prefixPattern is the form of a tag prefix: letters, digits, dots, dashes, underscores and slashes, so a prefix never
// holds a glob character or white space.
var prefixPattern = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// inputPattern is the form of a flake input's name.
var inputPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_'-]*$`)

// The reasons a pin's command line is refused with.
const (
	reasonMissing = "missing"
	reasonPrefix  = "holds a character other than a letter, digit, dot, dash, underscore or slash"
	reasonFlake   = "is neither an absolute path nor one that starts with ~/"
	reasonInput   = "is not a flake input name"
	reasonURL     = "holds " + tagSlot + " not exactly once"
)

// pinInvocation is a parsed `pin` command line: its mode, the candidate and the pin's parameters.
type pinInvocation struct {
	mode      string
	candidate string
	branch    string
	prefix    string
	flake     string
	input     string
	url       string
}

// parsePin reads `<mode> -candidate SHA <flags>` from args, the arguments after `pin`. The mode is check or run. Every
// flag is required and must have its form, as pinProblem checks. Any refusal wraps errUsage.
func parsePin(args []string) (pinInvocation, error) {
	if len(args) == 0 {
		return pinInvocation{}, fmt.Errorf("%w: pin takes check or run", errUsage)
	}
	inv := pinInvocation{mode: args[0]}
	if inv.mode != modeCheck && inv.mode != modeRun {
		return pinInvocation{}, fmt.Errorf("%w: unknown mode %q", errUsage, inv.mode)
	}
	flags := flag.NewFlagSet(subcommandPin+" "+inv.mode, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&inv.candidate, flagCandidate, "", "the commit the release carries")
	flags.StringVar(&inv.branch, flagBranch, "", "the flake origin's branch to pin on")
	flags.StringVar(&inv.prefix, flagPrefix, "", "what every version tag starts with")
	flags.StringVar(&inv.flake, flagFlake, "", "the flake repository, absolute or starting with ~/")
	flags.StringVar(&inv.input, flagInput, "", "the flake input to pin")
	flags.StringVar(&inv.url, flagURL, "", "the input's url, with "+tagSlot+" where the tag goes")
	if err := flags.Parse(args[1:]); err != nil {
		return pinInvocation{}, fmt.Errorf("%w: %w", errUsage, err)
	}
	if rest := flags.Args(); len(rest) > 0 {
		return pinInvocation{}, fmt.Errorf("%w: unexpected argument %q", errUsage, rest[0])
	}
	if field, reason := pinProblem(inv); field != "" {
		return pinInvocation{}, fmt.Errorf("%w: -%s: %s", errUsage, field, reason)
	}
	return inv, nil
}

// pinProblem returns the first flag of inv that is missing or has the wrong form, and why, or "", "" when inv is well
// formed. The values are checked for their form: a prefix of plain characters, a flake path that is absolute or starts
// with ~/, an input name, and a url that holds the tag slot exactly once.
func pinProblem(inv pinInvocation) (field, reason string) {
	required := []struct{ name, value string }{
		{flagCandidate, inv.candidate},
		{flagBranch, inv.branch},
		{flagPrefix, inv.prefix},
		{flagFlake, inv.flake},
		{flagInput, inv.input},
		{flagURL, inv.url},
	}
	for _, r := range required {
		if strings.TrimSpace(r.value) == "" {
			return r.name, reasonMissing
		}
	}
	switch {
	case !prefixPattern.MatchString(inv.prefix):
		return flagPrefix, reasonPrefix
	case !strings.HasPrefix(inv.flake, "/") && !strings.HasPrefix(inv.flake, "~/"):
		return flagFlake, reasonFlake
	case !inputPattern.MatchString(inv.input):
		return flagInput, reasonInput
	case strings.Count(inv.url, tagSlot) != 1:
		return flagURL, reasonURL
	}
	return "", ""
}

// pinMain runs the pin subcommand. args are the arguments after `pin`: the mode, then the flags.
func (d *deploy) pinMain(ctx context.Context, args []string) int {
	inv, err := parsePin(args)
	if err != nil {
		return d.refuse(err)
	}
	label := subcommandPin + " " + inv.mode
	candidate, err := d.resolveCandidate(ctx, inv.candidate)
	if err != nil {
		return d.fail(label, err)
	}
	flake, err := d.flakePath(inv.flake)
	if err != nil {
		return d.fail(label, err)
	}
	pin := &pinFlake{
		d:         d,
		candidate: candidate,
		branch:    inv.branch,
		prefix:    inv.prefix,
		flake:     flake,
		input:     inv.input,
		url:       inv.url,
	}
	if inv.mode == modeCheck {
		return d.checkPin(ctx, pin, label)
	}
	if err = d.carry(ctx, pin); err != nil {
		return d.fail(label, err)
	}
	return exitHeld
}

// checkPin reports the pin's postcondition: its facts on stdout, and on stderr why it does not hold.
func (d *deploy) checkPin(ctx context.Context, pin *pinFlake, label string) int {
	outcome, err := pin.check(ctx)
	if err != nil {
		return d.fail(label, err)
	}
	d.say(outcome.facts...)
	if outcome.held {
		return exitHeld
	}
	fmt.Fprintf(d.stderr, "orrery-deploy %s: %s\n", label, outcome.why)
	return exitFailed
}

// pinFlake is a pin: it pins a flake input to the newest version tag that contains the candidate, on the flake
// repository's origin branch.
type pinFlake struct {
	d         *deploy
	candidate string
	branch    string
	prefix    string
	flake     string
	input     string
	url       string
	// tag is the newest version tag on the orrery origin that contained the candidate at the last check.
	tag versionTag
	// origin is the commit the flake origin's branch named at the last check.
	origin string
}

// check lists the orrery origin's version tags and fetches the flake origin's branch. There must be a tag that contains
// the candidate, or the check fails: the tag step comes first. The postcondition holds when the branch's flake.nix sets
// the input's url to the pin's url with a version tag in its slot whose commit contains the candidate, and its
// flake.lock locks the input at that commit. A newer tag than the one the pin would make meets it too.
func (p *pinFlake) check(ctx context.Context) (verdict, error) {
	tags, err := p.d.originTags(ctx, p.d.repo, p.prefix)
	if err != nil {
		return verdict{}, err
	}
	containing, err := p.d.containingTags(ctx, p.d.repo, tags, p.candidate)
	if err != nil {
		return verdict{}, err
	}
	if len(containing) == 0 {
		return verdict{}, fmt.Errorf("no %s* version tag on %s contains candidate %s: the tag step comes first",
			p.prefix, remote, p.candidate)
	}
	p.tag = containing[0]
	p.origin, err = p.d.fetchBranch(ctx, p.flake, p.branch)
	if err != nil {
		return verdict{}, err
	}
	where := fmt.Sprintf("%s %s of %s", remote, p.branch, p.flake)
	facts := []string{fmt.Sprintf("%s is %s", where, p.origin)}
	nix, err := p.d.gitOut(ctx, p.flake, "show", trackingRef(p.branch)+":"+flakeNix)
	if err != nil {
		return verdict{}, fmt.Errorf("read %s of %s: %w", flakeNix, where, err)
	}
	url, err := inputURL(nix, p.input)
	if err != nil {
		return verdict{facts: facts, why: fmt.Sprintf("%s of %s: %v", flakeNix, where, err)}, nil
	}
	facts = append(facts, fmt.Sprintf("%s of %s sets %s.url to %q", flakeNix, where, p.input, url))
	pinned, found := p.pinnedTag(url, containing)
	if !found {
		why := fmt.Sprintf("%s.url %q names no %s* version tag that contains candidate %s", p.input, url, p.prefix,
			p.candidate)
		return verdict{facts: facts, why: why}, nil
	}
	facts = append(facts, fmt.Sprintf("tag %s peels to %s, which contains candidate %s", pinned.name, pinned.commit,
		p.candidate))
	lock, err := p.d.gitOut(ctx, p.flake, "show", trackingRef(p.branch)+":"+flakeLock)
	if err != nil {
		return verdict{facts: facts, why: fmt.Sprintf("read %s of %s: %v", flakeLock, where, err)}, nil
	}
	rev, err := lockedRev([]byte(lock), p.input)
	if err != nil {
		return verdict{facts: facts, why: fmt.Sprintf("%s of %s: %v", flakeLock, where, err)}, nil
	}
	if rev != pinned.commit {
		why := fmt.Sprintf("%s of %s locks %s at %s, not at tag %s's commit %s", flakeLock, where, p.input, rev,
			pinned.name, pinned.commit)
		return verdict{facts: facts, why: why}, nil
	}
	facts = append(facts, fmt.Sprintf("%s of %s locks %s at %s", flakeLock, where, p.input, rev))
	return verdict{held: true, facts: facts}, nil
}

// pinnedTag returns the tag of containing that url names in the slot of the pin's url, and whether it names one.
func (p *pinFlake) pinnedTag(url string, containing []versionTag) (versionTag, bool) {
	before, after, _ := strings.Cut(p.url, tagSlot)
	name, found := strings.CutPrefix(url, before)
	if !found {
		return versionTag{}, false
	}
	if name, found = strings.CutSuffix(name, after); !found {
		return versionTag{}, false
	}
	for _, tag := range containing {
		if tag.name == name {
			return tag, true
		}
	}
	return versionTag{}, false
}

// act makes the pin on the flake origin's branch without touching the flake repository's checkout. When origin refuses
// the push as a non-fast-forward (nonFastForward) because its branch moved while the pin was made, the pin starts
// again from the fetch, which may find the pin already holds, for as long as origin keeps moving. Each new start
// follows a refusal after which the branch names a commit other than the one the pin was made on, which is another
// writer's progress; a refusal with the branch unmoved ends the pin with origin's reason. There is no count of starts:
// a ctx that is done ends them.
func (p *pinFlake) act(ctx context.Context) error {
	for {
		moved, err := p.pin(ctx)
		if err != nil || !moved {
			return err
		}
		if err = ctx.Err(); err != nil {
			return fmt.Errorf("%s %s of %s moved during each pin until the pin was stopped: %w", remote, p.branch,
				p.flake, err)
		}
		again, err := p.check(ctx)
		if err != nil {
			return err
		}
		if again.held {
			p.d.say(fmt.Sprintf("%s %s of %s already holds a pin that contains the candidate", remote, p.branch,
				p.flake))
			return nil
		}
	}
}

// pin makes the pin once, in a temporary worktree of the flake repository detached at the branch's commit from the
// last check: it rewrites the input's url line to the tag, runs `nix flake update <input>`, checks the new flake.lock
// locks the input at the tag's commit, commits only flake.nix and flake.lock, and pushes the commit to the branch,
// never forced. It reports moved when origin refused the push because its branch had moved. The temporary worktree is
// always removed.
func (p *pinFlake) pin(ctx context.Context) (moved bool, err error) {
	dir, err := os.MkdirTemp(p.d.tempDir, "orrery-pin-")
	if err != nil {
		return false, fmt.Errorf("make the pin's temporary directory: %w", err)
	}
	worktree := filepath.Join(dir, "flake")
	defer func() {
		err = errors.Join(err, p.removeWorktree(context.WithoutCancel(ctx), dir, worktree))
	}()
	if _, err = p.d.gitOut(ctx, p.flake, "worktree", "add", "--detach", worktree, p.origin); err != nil {
		return false, fmt.Errorf("add the pin's temporary worktree: %w", err)
	}
	if rewriteErr := p.rewrite(ctx, worktree); rewriteErr != nil {
		return false, rewriteErr
	}
	message := p.input + ": pin " + p.tag.name
	if _, err = p.d.gitOut(ctx, worktree, "add", "--", flakeNix, flakeLock); err != nil {
		return false, err
	}
	if _, err = p.d.gitOut(ctx, worktree, "commit", "-q", "-m", message, "--", flakeNix, flakeLock); err != nil {
		return false, fmt.Errorf("commit the pin: %w", err)
	}
	commit, err := p.d.gitOut(ctx, worktree, "rev-parse", "HEAD")
	if err != nil {
		return false, err
	}
	_, pushErr := p.d.remoteOut(ctx, worktree, "push", remote, "HEAD:refs/heads/"+p.branch)
	if pushErr == nil {
		p.d.say(fmt.Sprintf("pushed %s (%s) to %s %s of %s, which was %s", commit, message, remote, p.branch, p.flake,
			p.origin))
		return false, nil
	}
	if !nonFastForward(pushErr) {
		return false, fmt.Errorf("%s refused the push of the pin to %s: %w", remote, p.branch, pushErr)
	}
	now, err := p.d.fetchBranch(ctx, p.flake, p.branch)
	if err != nil {
		return false, err
	}
	if now == p.origin {
		return false, fmt.Errorf("%s refused the push of the pin to %s: %w", remote, p.branch, pushErr)
	}
	p.d.say(fmt.Sprintf("%s %s of %s moved from %s to %s while the pin was made, so the pin starts again; "+
		"the push was refused: %v", remote, p.branch, p.flake, p.origin, now, pushErr))
	return true, nil
}

// nonFastForward reports whether err is git refusing a push because the remote branch holds commits the pushed one
// does not: git names that refusal non-fast-forward, or fetch first when it does not have the remote's commits. Any
// other refusal, such as a hook's or a protected branch's, is not one, whatever the branch has done meanwhile.
func nonFastForward(err error) bool {
	var gitErr *hostexec.GitError
	if !errors.As(err, &gitErr) {
		return false
	}
	text := string(gitErr.Stderr) + string(gitErr.Stdout)
	return strings.Contains(text, "[rejected]") &&
		(strings.Contains(text, "(non-fast-forward)") || strings.Contains(text, "(fetch first)"))
}

// rewrite sets the input's url line in worktree's flake.nix to the tag, runs `nix flake update <input>` there, and
// checks the flake.lock it writes locks the input at the tag's commit. The files are read and written only inside
// worktree.
func (p *pinFlake) rewrite(ctx context.Context, worktree string) (err error) {
	root, err := os.OpenRoot(worktree)
	if err != nil {
		return fmt.Errorf("open the pin's temporary worktree: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	info, err := root.Stat(flakeNix)
	if err != nil {
		return fmt.Errorf("stat %s: %w", flakeNix, err)
	}
	text, err := root.ReadFile(flakeNix)
	if err != nil {
		return fmt.Errorf("read %s: %w", flakeNix, err)
	}
	rewritten, err := setInputURL(string(text), p.input, strings.Replace(p.url, tagSlot, p.tag.name, 1))
	if err != nil {
		return fmt.Errorf("%s: %w", flakeNix, err)
	}
	if err = root.WriteFile(flakeNix, []byte(rewritten), info.Mode().Perm()); err != nil {
		return fmt.Errorf("write %s: %w", flakeNix, err)
	}
	argv := []string{"nix", "flake", "update", p.input}
	if err = p.d.machine.Run(ctx, worktree, argv, p.d.stderr, p.d.stderr); err != nil {
		return fmt.Errorf("%w", err)
	}
	lock, err := root.ReadFile(flakeLock)
	if err != nil {
		return fmt.Errorf("read %s: %w", flakeLock, err)
	}
	rev, err := lockedRev(lock, p.input)
	if err != nil {
		return fmt.Errorf("%s after %s: %w", flakeLock, strings.Join(argv, " "), err)
	}
	if rev != p.tag.commit {
		return fmt.Errorf("%s locked %s at %s, not at tag %s's commit %s", strings.Join(argv, " "), p.input, rev,
			p.tag.name, p.tag.commit)
	}
	return nil
}

// removeWorktree removes the pin's temporary worktree from the flake repository, and then its directory.
func (p *pinFlake) removeWorktree(ctx context.Context, dir, worktree string) error {
	var removeErr error
	if _, err := os.Stat(worktree); err == nil {
		_, removeErr = p.d.gitOut(ctx, p.flake, "worktree", "remove", "--force", worktree)
	}
	if err := os.RemoveAll(dir); err != nil {
		removeErr = errors.Join(removeErr, fmt.Errorf("remove the pin's temporary directory: %w", err))
	}
	return removeErr
}

// urlLine returns the pattern of the line of flake.nix that sets input's url, `input.url = "...";` or
// `inputs.input.url = "...";`, with the url as its one group.
func urlLine(input string) *regexp.Regexp {
	return regexp.MustCompile(
		`(?m)^[ \t]*(?:inputs\.)?` + regexp.QuoteMeta(input) + `\.url[ \t]*=[ \t]*"([^"]*)"[ \t]*;`,
	)
}

// inputURL returns the url that text, a flake.nix, sets input to. text must set it on exactly one line.
func inputURL(text, input string) (string, error) {
	matches := urlLine(input).FindAllStringSubmatch(text, -1)
	if len(matches) != 1 {
		return "", fmt.Errorf("%d lines set %s.url, not exactly one", len(matches), input)
	}
	return matches[0][1], nil
}

// setInputURL returns text, a flake.nix, with the url on the one line that sets input's url replaced by url.
func setInputURL(text, input, url string) (string, error) {
	matches := urlLine(input).FindAllStringSubmatchIndex(text, -1)
	if len(matches) != 1 {
		return "", fmt.Errorf("%d lines set %s.url, not exactly one", len(matches), input)
	}
	start, end := matches[0][2], matches[0][3]
	return text[:start] + url + text[end:], nil
}

// flakeLockFile is the part of a flake.lock a pin reads: the root node's name and each node's inputs and locked rev.
type flakeLockFile struct {
	Root  string              `json:"root"`
	Nodes map[string]lockNode `json:"nodes"`
}

// lockNode is one node of a flake.lock.
type lockNode struct {
	// Inputs maps each input's name to the node it locks to, a node name, or a follows path, a list.
	Inputs map[string]json.RawMessage `json:"inputs"`
	Locked struct {
		Rev string `json:"rev"`
	} `json:"locked"`
}

// lockedRev returns the commit lock, a flake.lock, locks input at: the locked rev of the node the root node's input
// names.
func lockedRev(lock []byte, input string) (string, error) {
	var file flakeLockFile
	if err := json.Unmarshal(lock, &file); err != nil {
		return "", fmt.Errorf("not a flake lock: %w", err)
	}
	rootName := file.Root
	if rootName == "" {
		rootName = "root"
	}
	root, found := file.Nodes[rootName]
	if !found {
		return "", fmt.Errorf("no root node %q", rootName)
	}
	var nodeName string
	if err := json.Unmarshal(root.Inputs[input], &nodeName); err != nil {
		return "", fmt.Errorf("the root node's input %s names no node: %w", input, err)
	}
	node, found := file.Nodes[nodeName]
	if !found || node.Locked.Rev == "" {
		return "", fmt.Errorf("node %q of input %s locks no rev", nodeName, input)
	}
	return node.Locked.Rev, nil
}
