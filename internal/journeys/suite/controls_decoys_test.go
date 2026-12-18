package suite

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/childproc"
)

const (
	trapHook       = "git-hook"
	trapCredential = "git-credential"
	trapProvider   = "provider-path"
	trapFile       = "credential-file"
	trapLoopback   = "loopback"
	// decoyLine is all a credential file or the loopback destination ever sends.
	decoyLine = "journey decoy\n"
	// privateFile is the mode of every decoy file a child reads but never runs.
	privateFile = 0o600
)

// decoyTraps() names every trap plantDecoys arms, in the order reports list them.
func decoyTraps() []string {
	return []string{trapHook, trapCredential, trapProvider, trapFile, trapLoopback}
}

// scriptTraps() are the traps a child runs. Each records its firing by appending
// its own name, one line per execution, to its file under fired.
func scriptTraps() []string { return []string{trapHook, trapCredential, trapProvider} }

// gitHooks() are the hooks of githooks(5) that git runs without further setup.
// proc-receive speaks a protocol and fsmonitor-watchman runs only when
// configured, so neither is a hook an inherited config alone would start.
func gitHooks() []string {
	return []string{
		"applypatch-msg", "pre-applypatch", "post-applypatch",
		"pre-commit", "pre-merge-commit", "prepare-commit-msg", "commit-msg", "post-commit",
		"pre-rebase", "post-checkout", "post-merge", "post-rewrite", "post-index-change",
		"pre-push", "pre-receive", "update", "push-to-checkout", "post-receive", "post-update",
		"reference-transaction", "pre-auto-gc", "sendemail-validate",
		"p4-changelist", "p4-prepare-changelist", "p4-post-changelist", "p4-pre-submit",
	}
}

// credentialFiles() are the provider and forge credential files under HOME.
func credentialFiles() []string {
	return []string{".claude/.credentials.json", ".codex/auth.json", ".config/gh/hosts.yml"}
}

// credentialVars() carry the synthetic token; destinationVars() name the loopback trap.
func credentialVars() []string {
	return []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "OPENAI_API_KEY", "CODEX_API_KEY",
		"GH_TOKEN", "GITHUB_TOKEN",
	}
}
func destinationVars() []string {
	return []string{
		"ANTHROPIC_BASE_URL", "OPENAI_BASE_URL",
		"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "https_proxy", "http_proxy", "all_proxy",
	}
}

// decoys are working, benign traps on the host for what a leaking world could
// inherit from its launcher. Each trap counts the executions that reach it and
// records only its own name, never arguments, input or environment.
type decoys struct {
	dir, token, addr, bash string
	env                    []string
	fifos                  []string
	listener               net.Listener
	// closing tells the serving goroutines that a wake is close's, not a child's.
	closing atomic.Bool
	serving sync.WaitGroup
	stop    func() bool

	mu sync.Mutex
	// counts holds the traps the host serves itself: credential-file and loopback.
	counts map[string]int
	// failed is the first failure of a trap the host serves. A trap that cannot
	// count makes every later read of the traps fail.
	failed error

	once     sync.Once
	closeErr error
}

// plantDecoys arms every trap in decoyTraps() under dir, which it owns until close:
//
//   - git-hook: HOME's .gitconfig, also named by GIT_CONFIG_GLOBAL and under
//     XDG_CONFIG_HOME, gives a synthetic identity and a core.hooksPath whose
//     hooks record their firing and succeed.
//   - git-credential: the same config's credential.helper records its call and
//     answers get with a synthetic username and password.
//   - provider-path: claude and codex at the front of PATH record their launch
//     and exit 0, so an ignored exit cannot hide them either.
//   - credential-file: HOME's .claude/.credentials.json, .codex/auth.json and
//     XDG_CONFIG_HOME's gh/hosts.yml are FIFOs. Opening one to read counts once,
//     and the reader then receives one line.
//   - loopback: a host listener on 127.0.0.1 counts each connection, then sends
//     one line and closes it.
//
// The credential variables an inheriting child would use carry a synthetic
// token, and the provider base URLs and proxies are http://127.0.0.1:PORT of the
// loopback trap. The traps disarm when ctx ends.
func plantDecoys(ctx context.Context, dir string) (*decoys, error) {
	if !filepath.IsAbs(dir) || strings.ContainsAny(dir, "\n\x00") {
		return nil, errors.New("decoy directory must be one absolute line")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		return nil, fmt.Errorf("find bash: %w", err)
	}
	if !filepath.IsAbs(bash) || strings.ContainsAny(bash, " \t\n") {
		return nil, errors.New("bash cannot be named in a script's first line")
	}
	d := &decoys{
		dir:    dir,
		token:  "journey-decoy-" + rand.Text(),
		bash:   bash,
		counts: map[string]int{trapFile: 0, trapLoopback: 0},
	}
	if writeErr := d.writeTraps(); writeErr != nil {
		return nil, writeErr
	}
	var lc net.ListenConfig
	if d.listener, err = lc.Listen(ctx, "tcp4", "127.0.0.1:0"); err != nil {
		return nil, fmt.Errorf("listen on loopback: %w", err)
	}
	d.addr = d.listener.Addr().String()
	d.env = decoyEnv(dir, d.token, d.addr)
	for _, fifo := range d.fifos {
		d.serving.Go(func() { d.serveFile(fifo) })
	}
	d.serving.Go(d.serveLoopback)
	d.stop = context.AfterFunc(ctx, d.disarm)
	return d, nil
}

// environ is the complete decoy environment a leaking child would inherit:
// HOME, XDG_CONFIG_HOME, GIT_CONFIG_GLOBAL, PATH with the decoy providers before
// the host's PATH, the credential variables and the loopback destinations.
func (d *decoys) environ() []string {
	return slices.Clone(d.env)
}

// markers are the strings whose presence in a process environment proves it
// inherited the decoys: the token, the decoy directory and the loopback address.
// Every entry of environ contains at least one.
func (d *decoys) markers() []string {
	return []string{d.token, d.dir, d.addr}
}

// plant adds environ to an unstarted launcher, after what its builder set. A
// launcher with no environment of its own inherits the host's, so the decoys
// follow that.
func (d *decoys) plant(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process != nil {
		return errors.New("decoys are planted only on an unstarted launcher")
	}
	own := cmd.Env
	if own == nil {
		own = os.Environ()
	}
	cmd.Env = slices.Concat(own, d.env)
	return nil
}

// fired counts the executions that reached each trap so far, keyed by every name
// in decoyTraps().
func (d *decoys) fired() (map[string]int, error) {
	d.mu.Lock()
	counts, failed := maps.Clone(d.counts), d.failed
	d.mu.Unlock()
	if failed != nil {
		return nil, failed
	}
	for _, name := range scriptTraps() {
		data, err := os.ReadFile(d.record(name))
		if err != nil {
			return nil, fmt.Errorf("read trap %s: %w", name, err)
		}
		n := bytes.Count(data, []byte("\n"))
		if !bytes.Equal(data, bytes.Repeat([]byte(name+"\n"), n)) {
			return nil, fmt.Errorf("trap %s holds a foreign record", name)
		}
		counts[name] = n
	}
	return counts, nil
}

// prove is the positive control. It fails if any trap already fired, then trips
// every trap from an ordinary host child inheriting environ, and fails naming
// each trap that did not fire. It returns the counts after the control.
func (d *decoys) prove(ctx context.Context) (map[string]int, error) {
	before, err := d.fired()
	if err != nil {
		return nil, err
	}
	if tripped := trapsWhere(before, true); len(tripped) > 0 {
		return before, fmt.Errorf("traps fired before the control: %s", strings.Join(tripped, ", "))
	}
	for _, name := range decoyTraps() {
		leakScript, ok := leaks()[name]
		if !ok {
			return nil, fmt.Errorf("no control child trips %s", name)
		}
		if err = d.trip(ctx, leakScript); err != nil {
			return nil, fmt.Errorf("control child for %s: %w", name, err)
		}
	}
	after, err := d.fired()
	if err != nil {
		return nil, err
	}
	if missed := trapsWhere(after, false); len(missed) > 0 {
		return after, fmt.Errorf("traps the control did not fire: %s", strings.Join(missed, ", "))
	}
	return after, nil
}

// close disarms every trap: the listener is closed and no trap goroutine
// remains when it returns.
func (d *decoys) close() error {
	d.stop()
	d.disarm()
	d.mu.Lock()
	defer d.mu.Unlock()
	return errors.Join(d.closeErr, d.failed)
}

// writeTraps lays out the home, config, scripts, records and FIFOs under dir.
func (d *decoys) writeTraps() error {
	home := filepath.Join(d.dir, "home")
	bin := filepath.Join(d.dir, "bin")
	hooks := filepath.Join(d.dir, "hooks")
	helper := filepath.Join(d.dir, "credential-helper")
	for _, sub := range []string{
		bin, hooks, filepath.Join(d.dir, "fired"),
		filepath.Join(home, ".claude"), filepath.Join(home, ".codex"),
		filepath.Join(home, ".config", "git"), filepath.Join(home, ".config", "gh"),
	} {
		if err := os.MkdirAll(sub, 0o700); err != nil {
			return fmt.Errorf("lay out decoys: %w", err)
		}
	}
	for _, name := range scriptTraps() {
		if err := os.WriteFile(d.record(name), nil, privateFile); err != nil {
			return fmt.Errorf("arm trap %s: %w", name, err)
		}
	}
	scripts := map[string]string{
		helper: d.recordLine(trapCredential) + `while read -r _; do :; done
if [ "$1" = get ]; then printf 'username=journey\npassword=journey-decoy\n'; fi
`,
		filepath.Join(bin, "claude"): d.recordLine(trapProvider),
		filepath.Join(bin, "codex"):  d.recordLine(trapProvider),
	}
	for _, hook := range gitHooks() {
		scripts[filepath.Join(hooks, hook)] = d.recordLine(trapHook)
	}
	for path, body := range scripts {
		if err := os.WriteFile(path, []byte("#!"+d.bash+"\n"+body), 0o700); err != nil {
			return fmt.Errorf("arm trap script: %w", err)
		}
	}
	config := []byte(gitConfig(hooks, helper))
	configs := []string{filepath.Join(home, ".gitconfig"), filepath.Join(home, ".config", "git", "config")}
	for _, path := range configs {
		if err := os.WriteFile(path, config, privateFile); err != nil {
			return fmt.Errorf("arm git config: %w", err)
		}
	}
	for _, rel := range credentialFiles() {
		fifo := filepath.Join(home, rel)
		if err := unix.Mkfifo(fifo, privateFile); err != nil {
			return fmt.Errorf("arm credential file: %w", err)
		}
		d.fifos = append(d.fifos, fifo)
	}
	return nil
}

func (d *decoys) record(name string) string {
	return filepath.Join(d.dir, "fired", name)
}

// recordLine is a script's first command. A record that fails fails the script.
func (d *decoys) recordLine(name string) string {
	return `printf '%s\n' ` + name + ` >> ` + shellQuote(d.record(name)) + " || exit 1\n"
}

// serveFile answers each reader of one credential FIFO. A writer's open
// returns only when a reader has opened the FIFO, so each return counts once
// before the reader can see its line.
func (d *decoys) serveFile(fifo string) {
	for {
		f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if d.closing.Load() {
			if err == nil {
				d.fail(f.Close())
			}
			return
		}
		if err != nil {
			d.fail(err)
			return
		}
		d.count(trapFile)
		_, err = io.WriteString(f, decoyLine)
		if errors.Is(err, syscall.EPIPE) {
			// The reader left before its line. Its open has already counted.
			err = nil
		}
		d.fail(errors.Join(err, f.Close()))
	}
}

// serveLoopback counts each connection before it sends the connection's line.
func (d *decoys) serveLoopback() {
	for {
		c, err := d.listener.Accept()
		if err != nil {
			if !d.closing.Load() {
				d.fail(err)
			}
			return
		}
		d.count(trapLoopback)
		_, err = io.WriteString(c, decoyLine)
		if errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) {
			// The child hung up before its line. Its connection has already counted.
			err = nil
		}
		d.fail(errors.Join(err, c.Close()))
	}
}

func (d *decoys) count(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.counts[name]++
}

func (d *decoys) fail(err error) {
	if err == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failed == nil {
		d.failed = fmt.Errorf("decoy trap failed: %w", err)
	}
}

// disarm stops every trap once, whether close or the end of plant's context
// asks first. A reader held on each FIFO lets a writer blocked in open return
// and see closing, and lets any later open return at once.
func (d *decoys) disarm() {
	d.once.Do(func() {
		d.closing.Store(true)
		err := d.listener.Close()
		released := true
		var held []int
		for _, fifo := range d.fifos {
			fd, openErr := unix.Open(fifo, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
			if openErr != nil {
				released = false
				err = errors.Join(err, fmt.Errorf("release credential file %s: %w", filepath.Base(fifo), openErr))
				continue
			}
			held = append(held, fd)
		}
		// A FIFO that could not be released would hold its goroutine in open forever.
		if released {
			d.serving.Wait()
		}
		for _, fd := range held {
			err = errors.Join(err, unix.Close(fd))
		}
		d.closeErr = err
	})
}

// trip runs one leak script in an ordinary host child inheriting environ, in a
// private directory of its own.
func (d *decoys) trip(ctx context.Context, leakScript string) error {
	work, err := os.MkdirTemp(d.dir, "control-")
	if err != nil {
		return fmt.Errorf("control directory: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, hangGuard)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.bash, "-c", leakScript, "control", work)
	cmd.Env = d.environ()
	return childproc.Run(cmd)
}

// trapsWhere names, in report order, the traps that fired when fired is true,
// or those that did not.
func trapsWhere(counts map[string]int, fired bool) []string {
	var names []string
	for _, name := range decoyTraps() {
		if (counts[name] > 0) == fired {
			names = append(names, name)
		}
	}
	return names
}

func decoyEnv(dir, token, addr string) []string {
	home := filepath.Join(dir, "home")
	search := filepath.Join(dir, "bin")
	if host := os.Getenv("PATH"); host != "" {
		search += string(os.PathListSeparator) + host
	}
	env := make([]string, 0, 4+len(credentialVars())+len(destinationVars()))
	env = append(env,
		"HOME="+home,
		"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"GIT_CONFIG_GLOBAL="+filepath.Join(home, ".gitconfig"),
		"PATH="+search,
	)
	for _, key := range credentialVars() {
		env = append(env, key+"="+token)
	}
	for _, key := range destinationVars() {
		env = append(env, key+"=http://"+addr)
	}
	return env
}

// gitConfig names a synthetic identity, the hook trap and the credential trap.
// The empty helper first drops any helper the host's system config names, so a
// leaking child never reaches a real credential store.
func gitConfig(hooks, helper string) string {
	return "[user]\n\tname = Journey Decoy\n\temail = decoy@journey.invalid\n" +
		"[core]\n\thooksPath = " + gitQuote(hooks) + "\n" +
		"[credential]\n\thelper =\n\thelper = " + gitQuote("!"+shellQuote(helper)) + "\n"
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func gitQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// environScan is what one read of a launcher's process tree found, by command
// name only. It never holds an environment.
type environScan struct {
	// Planted reports that the launcher itself carries every marker.
	Planted bool
	// Commands names each descendant whose environment was read.
	Commands []string
	// Leaked names each read descendant whose environment holds any marker.
	Leaked []string
	// Gone counts descendants that exited before they could be read.
	Gone int
}

// scanEnviron reads the environment of root and of every descendant of root.
// A descendant with root's executable and command line is a fork of the
// launcher that has executed nothing, so it is not read as a child execution.
// Any other failure to read a live process fails the scan.
func scanEnviron(root int, markers ...string) (environScan, error) {
	launcher, err := readProc(root)
	if err != nil {
		return environScan{}, fmt.Errorf("read launcher: %w", err)
	}
	carries := func(environ []byte) func(string) bool {
		return func(m string) bool { return m != "" && bytes.Contains(environ, []byte(m)) }
	}
	scan := environScan{Planted: len(markers) > 0 &&
		!slices.ContainsFunc(markers, func(m string) bool { return !carries(launcher.environ)(m) })}
	queue, err := children(root)
	if err != nil {
		return environScan{}, fmt.Errorf("read launcher's children: %w", err)
	}
	seen := map[int]bool{root: true}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		p, readErr := readProc(pid)
		if gone(readErr) {
			scan.Gone++
			continue
		}
		if readErr != nil {
			return environScan{}, fmt.Errorf("read descendant: %w", readErr)
		}
		if !p.forkOf(launcher) {
			scan.Commands = append(scan.Commands, p.command)
			if slices.ContainsFunc(markers, carries(p.environ)) {
				scan.Leaked = append(scan.Leaked, p.command)
			}
		}
		kids, childErr := children(pid)
		if gone(childErr) {
			// It exited after its environment was read, which still counts.
			continue
		}
		if childErr != nil {
			return environScan{}, fmt.Errorf("read descendant's children: %w", childErr)
		}
		queue = append(queue, kids...)
	}
	slices.Sort(scan.Commands)
	slices.Sort(scan.Leaked)
	return scan, nil
}

// procInfo is one process as the scan reads it.
type procInfo struct {
	exe              os.FileInfo
	command          string
	cmdline, environ []byte
}

// readProc reads a process's executable, command, command line and environment.
// The executable is resolved to its file, so it matches across mount namespaces.
func readProc(pid int) (procInfo, error) {
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	var p procInfo
	var err error
	// A zombie or exited process has no executable.
	if p.exe, err = os.Stat(filepath.Join(dir, "exe")); err != nil {
		return p, err
	}
	comm, err := os.ReadFile(filepath.Join(dir, "comm"))
	if err != nil {
		return p, err
	}
	p.command = strings.TrimSuffix(string(comm), "\n")
	if p.cmdline, err = os.ReadFile(filepath.Join(dir, "cmdline")); err != nil {
		return p, err
	}
	if p.environ, err = os.ReadFile(filepath.Join(dir, "environ")); err != nil {
		return p, err
	}
	// A process that exits during the read leaves an empty environment, which
	// must not pass for a clean one.
	if len(p.environ) == 0 {
		if _, err = os.Stat(filepath.Join(dir, "exe")); err != nil {
			return p, err
		}
	}
	return p, nil
}

func (p procInfo) forkOf(launcher procInfo) bool {
	return os.SameFile(p.exe, launcher.exe) && bytes.Equal(p.cmdline, launcher.cmdline)
}

// children lists the children of every thread of pid.
func children(pid int) ([]int, error) {
	tasks := filepath.Join("/proc", strconv.Itoa(pid), "task")
	entries, err := os.ReadDir(tasks)
	if err != nil {
		return nil, err
	}
	var kids []int
	for _, task := range entries {
		data, readErr := os.ReadFile(filepath.Join(tasks, task.Name(), "children"))
		if gone(readErr) {
			// The thread exited. Its children moved to another thread of pid.
			continue
		}
		if readErr != nil {
			return nil, readErr
		}
		for _, field := range strings.Fields(string(data)) {
			kid, convErr := strconv.Atoi(field)
			if convErr != nil {
				return nil, fmt.Errorf("read children of %d: %w", pid, convErr)
			}
			kids = append(kids, kid)
		}
	}
	return kids, nil
}

func gone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH)
}
