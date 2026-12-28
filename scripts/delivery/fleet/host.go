package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/redact"
)

var (
	identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	// errOffline means that a host was not reached, which says nothing about its state.
	errOffline = errors.New("the host cannot be reached")
)

const (
	// unreachable is the exit code of ssh when it did not reach the host.
	unreachable  = 255
	outputLimit  = 4000
	probeTimeout = time.Minute
	defaultPoll  = 5 * time.Second
	// defaultGrace is how long a watch keeps asking the inbox after it reads a settled outcome of a host that answered.
	// The controller that settled it raises the same incident, so the owner is paged only if that did not happen.
	defaultGrace = 2 * time.Minute
)

// settings is one host's entry in fleet.json, over the file's defaults. Commands are argv lists of approved programs.
type settings struct {
	Platform string `json:"platform"`
	// Reach runs a command on this host from another one, such as ssh with sudo. It exits with 255 when it cannot.
	Reach []string `json:"reach"`
	// State keeps records, locks, holds and garbage collector roots across restarts of every service.
	State      string   `json:"state"`
	Profile    string   `json:"profile"`
	Current    string   `json:"current"`
	Nix        []string `json:"nix"`
	SetProfile []string `json:"setProfile"`
	Cache      struct {
		URL  string   `json:"url"`
		Push []string `json:"push"`
	} `json:"cache"`
	// Launch starts a process that survives the caller and Orrery. {unit} becomes a name for it.
	Launch []string `json:"launch"`
	// Authority answers now, with exit 0, whether a switch may be written. Without it no switch runs.
	Authority []string `json:"authority"`
	// JointGuard is installed only with the independent coordinator and site fence.
	JointGuard []string `json:"jointGuard,omitempty"`
	// Storage prints the identity of the store's schema, which decides whether an earlier system can open it.
	Storage  []string  `json:"storage"`
	Services []service `json:"services"`
	Probes   []probe   `json:"probes"`
	// Package and System are attributes of the configuration's flake.
	Package string `json:"package"`
	System  string `json:"system"`
	// Expect names the packages and units, as shell patterns, that a release is expected to change.
	Expect []string `json:"expect"`
	// EquivalentUnits names exact services eligible for a store reference comparison during prepare.
	EquivalentUnits []string `json:"equivalentUnits"`
	// Controller marks the host whose switch silences Orrery's own alerts.
	Controller bool `json:"controller"`
	PollMillis int  `json:"pollMillis"`
	// GraceMillis is how long a watch waits for the controller's own alert after a settled outcome. Zero is the default.
	GraceMillis int `json:"graceMillis"`
	// Receiver delivers one message to the owner without the controller. Inbox tells whether Orrery has an incident.
	Receiver []string `json:"receiver"`
	Inbox    []string `json:"inbox"`
}

type service struct {
	Name string   `json:"name"`
	PID  []string `json:"pid"`
	Exe  string   `json:"exe"`
}

type probe struct {
	Name    string   `json:"name"`
	Argv    []string `json:"argv"`
	Seconds int      `json:"seconds"`
	// Baseline probes must also pass before the switch.
	Baseline bool `json:"baseline"`
}

type host struct {
	settings

	name, config, exe string
	storeDir          string // Only disposable tests use a store outside /nix/store.
	all               map[string]settings
	// look overrides how long one look at a watched host may take. Only tests set it.
	lookTime time.Duration
}

func loadHost(config, name string) (*host, error) {
	config, err := filepath.Abs(config)
	if err != nil {
		return nil, fmt.Errorf("find fleet.json: %w", err)
	}
	data, err := os.ReadFile(config) //nolint:gosec // The operator names the project's own configuration.
	if err != nil {
		return nil, fmt.Errorf("read fleet.json: %w", err)
	}
	var file struct {
		Defaults json.RawMessage            `json:"defaults"`
		Hosts    map[string]json.RawMessage `json:"hosts"`
	}
	err = strict(data, &file)
	if err != nil {
		return nil, fmt.Errorf("read fleet.json: %w", err)
	}
	h := &host{name: name, config: config, storeDir: "/nix/store", all: map[string]settings{}}
	for id, raw := range file.Hosts {
		var s settings
		for _, layer := range []json.RawMessage{file.Defaults, raw} {
			if len(layer) == 0 {
				continue
			}
			err = strict(layer, &s)
			if err != nil {
				return nil, fmt.Errorf("read host %s in fleet.json: %w", id, err)
			}
		}
		if s.State == "" || s.Profile == "" || s.Current == "" || len(s.Services) == 0 {
			return nil, fmt.Errorf("host %s in fleet.json needs state, profile, current and services", id)
		}
		h.all[id] = s
	}
	own, ok := h.all[name]
	if !ok {
		return nil, fmt.Errorf("fleet.json has no host %q", name)
	}
	h.settings = own
	if h.exe, err = os.Executable(); err != nil {
		return nil, fmt.Errorf("find this program: %w", err)
	}
	return h, nil
}

func strict(data []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	return nil
}

func (h *host) poll() time.Duration {
	if h.PollMillis > 0 {
		return time.Duration(h.PollMillis) * time.Millisecond
	}
	return defaultPoll
}

// call is one command and what it printed.
type call struct {
	argv  []string
	stdin []byte
	files []*os.File
}

type reply struct {
	stdout, stderr string
	code           int
}

// both is everything that the command said, for a record.
func (r reply) both() string { return strings.TrimSpace(r.stdout + "\n" + r.stderr) }

// do runs a command. A program that could not run has the code -1, never an exit of its own.
func do(ctx context.Context, c call) reply {
	if len(c.argv) == 0 {
		return reply{code: -1, stderr: "no command is configured"}
	}
	cmd := exec.CommandContext(ctx, c.argv[0], c.argv[1:]...) //nolint:gosec // argv comes from the approved fleet.json.
	cmd.Stdin = bytes.NewReader(c.stdin)
	cmd.ExtraFiles = c.files
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || ctx.Err() != nil) {
		return reply{stdout.String(), stderr.String() + "\n" + err.Error(), -1}
	}
	return reply{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()}
}

// words runs a command that must succeed and returns its trimmed output.
func words(ctx context.Context, argv []string, more ...string) (string, error) {
	r := do(ctx, call{argv: join(argv, more...)})
	if r.code != 0 {
		return "", fmt.Errorf("%s %s exited with %d: %s", filepath.Base(first(argv)), strings.Join(more, " "), r.code,
			brief(r.both()))
	}
	return strings.TrimSpace(r.stdout), nil
}

func join(argv []string, more ...string) []string {
	return append(append([]string{}, argv...), more...)
}

func first(argv []string) string {
	if len(argv) == 0 {
		return "(not configured)"
	}
	return argv[0]
}

// brief makes output safe and short enough for a record.
func brief(text string) string {
	text = redact.Text(strings.TrimSpace(text))
	if len(text) > outputLimit {
		text = strings.ToValidUTF8(text[len(text)-outputLimit:], "")
	}
	return text
}

// remote is the argv of this helper on a host of the fleet.
func (h *host) remote(name string, args ...string) ([]string, error) {
	other, ok := h.all[name]
	if !ok {
		return nil, refuse("fleet.json has no host %q", name)
	}
	argv := []string{h.exe, "--config", h.config, "--host", name}
	if name != h.name {
		argv = append(append([]string{}, other.Reach...), argv...)
	}
	return append(argv, args...), nil
}

// ask runs one read-only command on a host and decodes its answer.
func (h *host) ask(ctx context.Context, name string, into any, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, h.lookLimit())
	defer cancel()
	argv, err := h.remote(name, args...)
	if err != nil {
		return err
	}
	r := do(ctx, call{argv: argv})
	if r.code == unreachable || r.code < 0 {
		return fmt.Errorf("%s: %w", name, errOffline)
	}
	if err = json.Unmarshal([]byte(r.stdout), into); err != nil || r.code == exitError {
		return fmt.Errorf("%s on %s exited with %d: %s", args[0], name, r.code, brief(r.both()))
	}
	return nil
}

// pass runs a command on another host with this input and output.
func (h *host) pass(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fail := func(v verdict, code int) int {
		if err := json.NewEncoder(stdout).Encode(v); err != nil {
			return exitError
		}
		return code
	}
	if len(args) <= 1 {
		return fail(verdict{outcomeError, "on needs a host and a command"}, exitError)
	}
	request, err := io.ReadAll(stdin)
	if err != nil {
		return fail(verdict{outcomeError, err.Error()}, exitError)
	}
	argv, err := h.remote(args[0], args[1:]...)
	if err != nil {
		return fail(verdict{outcomeRefused, err.Error()}, exitStop)
	}
	r := do(ctx, call{argv: argv, stdin: request})
	if r.code == unreachable || r.code < 0 {
		return fail(verdict{outcomeOffline, args[0] + " was not reached: " + brief(r.both())}, exitWait)
	}
	fmt.Fprint(stdout, r.stdout)
	fmt.Fprint(stderr, r.stderr)
	return r.code
}

// launch starts one of this helper's own loops where neither the caller nor Orrery can end it.
func (h *host) launch(ctx context.Context, command, id string) error {
	argv := []string{}
	for _, word := range h.Launch {
		argv = append(argv, strings.ReplaceAll(word, "{unit}", "orrery-fleet-"+command+"-"+id))
	}
	if len(argv) == 0 {
		return refuse("host %s has no launch command for a supervisor that survives Orrery", h.name)
	}
	if r := do(ctx, call{argv: append(argv, h.exe, "--config", h.config, "--host", h.name, command, id)}); r.code != 0 {
		return fmt.Errorf("start %s for %s: exit %d: %s", command, id, r.code, brief(r.both()))
	}
	return nil
}

type running struct {
	Name string `json:"name"`
	PID  int    `json:"pid"`
	// Package is where the kernel says that the running program comes from. Empty means that it does not run.
	Package string `json:"package"`
	Detail  string `json:"detail,omitempty"`
	// Unread means that the process manager gave no answer, so nothing is known.
	Unread bool `json:"unread,omitempty"`
}

// observation is what a host runs at one moment. Profile is the system that a boot would choose.
type observation struct {
	Profile  string    `json:"profile"`
	System   string    `json:"system"`
	Services []running `json:"services"`
	// Package is the one package that every service runs, or empty.
	Package string `json:"package"`
	// Revision is what that package says it was built from.
	Revision string `json:"revision,omitempty"`
	// Healthy means that every service runs the expected package. It claims nothing about its behavior.
	Healthy bool `json:"healthy"`
}

type observed struct {
	verdict

	Now observation `json:"now"`
}

func (o observation) at(system string) bool { return o.Profile == system && o.System == system }

func (o observation) runs(pkg string) bool { return pkg != "" && o.Package == pkg }

func (h *host) observe(ctx context.Context) (observation, error) {
	var o observation
	var err error
	if o.Profile, err = filepath.EvalSymlinks(h.Profile); err != nil {
		return o, fmt.Errorf("read the system profile: %w", err)
	}
	if o.System, err = filepath.EvalSymlinks(h.Current); err != nil {
		return o, fmt.Errorf("read the running system: %w", err)
	}
	for i, s := range h.Services {
		r := inspect(ctx, s)
		o.Services = append(o.Services, r)
		if i == 0 {
			o.Package = r.Package
		}
		if r.Package != o.Package {
			o.Package = ""
		}
	}
	if o.Healthy = o.Package != ""; o.Healthy {
		o.Revision = revisionOf(o.Package)
	}
	return o, nil
}

func inspect(ctx context.Context, s service) running {
	r := running{Name: s.Name}
	out, err := words(ctx, s.PID)
	if err == nil {
		r.PID, err = strconv.Atoi(out)
	}
	if err != nil {
		r.Unread, r.Detail = true, s.Name+" could not be inspected: "+err.Error()
		return r
	}
	if r.PID <= 0 {
		r.Detail = s.Name + " is not running"
		return r
	}
	exe, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(r.PID), "exe"))
	pkg, ok := strings.CutSuffix(exe, "/"+s.Exe)
	switch {
	case errors.Is(err, os.ErrNotExist):
		r.Detail = s.Name + " is not running"
	case err != nil:
		r.Unread, r.Detail = true, s.Name+" could not be inspected: "+err.Error()
	case !ok:
		r.Detail = s.Name + " runs " + exe
	default:
		r.Package = pkg
	}
	return r
}
