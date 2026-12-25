package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/rpcretry"
)

// SessionBaseURL is the URL the session client sends its RPCs to. The transport dials the session socket for every
// request, so the host name is never resolved.
const SessionBaseURL = "http://orreryd"

// sessionURLFlag sends the session verbs to serve at the URL that follows it.
const sessionURLFlag = "--url"

// sessionVerbUsage is the usage error for a session command that names no verb.
const sessionVerbUsage = "session: want a verb: start, say, answer, interrupt, stop, seen, or watch"

// sessionStartForm names the arguments of `session start`.
const sessionStartForm = "[--host HOST] [--harness claude|codex|antigravity|muse] [--model MODEL] DIR PROMPT"

// Argument counts of the session verbs that take arguments after the verb.
const (
	sessionOneArg    = 1
	sessionTwoArgs   = 2
	sessionThreeArgs = 3
)

// sessionDialError reports that the session socket cannot be dialed.
type sessionDialError struct {
	err error
}

// Error returns the dial failure.
func (e sessionDialError) Error() string {
	return e.err.Error()
}

// Unwrap returns the dial failure.
func (e sessionDialError) Unwrap() error {
	return e.err
}

// Session implements `orrery session [--url URL] VERB ARGS`. Without --url, every verb but watch is an RPC over the
// Engine service on the private session socket beside daemonSocket, and start, say, and stop retry an Unavailable
// answer within rpcretry.Window. An attempt that never connected to the session socket asks orreryd on daemonSocket
// whether sessions are on, and those retries end at once when it says they are off. watch reads the session's events
// from the local store. With --url, the verbs go through serve at URL instead, and no socket is dialed. Start writes
// the new session's id to out and nothing else.
func Session(ctx context.Context, daemonSocket string, args []string, out io.Writer, getenv func(string) string) error {
	return SessionWithClock(ctx, rpcretry.SystemClock{}, daemonSocket, args, out, getenv)
}

// SessionWithClock is Session with the clock its retries wait on.
func SessionWithClock(
	ctx context.Context,
	clock rpcretry.Clock,
	daemonSocket string,
	args []string,
	out io.Writer,
	getenv func(string) string,
) error {
	return session(ctx, clock, daemonSocket, args, out, getenv)
}

// session is Session with the clock its retries wait on.
func session(
	ctx context.Context,
	clock rpcretry.Clock,
	daemonSocket string,
	args []string,
	out io.Writer,
	getenv func(string) string,
) error {
	if len(args) > 0 && args[0] == sessionURLFlag {
		if len(args) < sessionTwoArgs || args[1] == "" {
			return usageError{msg: "session: --url needs a URL"}
		}
		return sessionURL(ctx, clock, args[1], args[2:], out)
	}
	if len(args) == 0 {
		return usageError{msg: sessionVerbUsage}
	}
	verb, rest := args[0], args[1:]
	if verb == "watch" {
		return SessionWatch(ctx, rest, out, getenv)
	}
	socketPath := protocol.SessionSocketPath(daemonSocket)
	client := enginev1connect.NewEngineClient(SessionHTTPClient(socketPath), SessionBaseURL)
	switch verb {
	case moveVerb, "inspect":
		return sessionPlacement(ctx, clock, socketPath, verb, rest, out)
	case "start":
		return sessionStart(ctx, clock, client, daemonSocket, socketPath, rest, out)
	case "say":
		return sessionSay(ctx, clock, client, daemonSocket, socketPath, rest)
	case "answer":
		return sessionAnswer(ctx, client, socketPath, rest)
	case "interrupt":
		return sessionInterrupt(ctx, client, socketPath, rest)
	case "stop":
		return sessionStop(ctx, clock, client, daemonSocket, socketPath, rest)
	case "seen":
		return sessionSeen(ctx, client, socketPath, rest)
	default:
		return usageError{msg: fmt.Sprintf("session: unknown verb %q", verb)}
	}
}

// sessionStartArgs is the parsed arguments of `session start`.
type sessionStartArgs struct {
	goal    *v1.GoalSpec
	host    string
	harness string
	model   string
	dir     string
	prompt  string
}

// parseStartArgs accepts each override once, in any order. An empty host selects the controller.
func parseStartArgs(args []string) (sessionStartArgs, bool) {
	var start sessionStartArgs
	for len(args) >= sessionTwoArgs {
		switch args[0] {
		case "--goal", "--duration", "--deadline", "--at-limit", "--token-budget":
			if !startGoalFlag(&start, args[0], args[1]) {
				return sessionStartArgs{}, false
			}
		case "--host":
			if start.host != "" || args[1] == "" {
				return sessionStartArgs{}, false
			}
			start.host = args[1]
		case "--harness":
			if start.harness != "" || roles.CheckHarness(args[1]) != nil {
				return sessionStartArgs{}, false
			}
			start.harness = args[1]
		case "--model":
			if start.model != "" || args[1] == "" {
				return sessionStartArgs{}, false
			}
			start.model = args[1]
		default:
			start.dir, start.prompt = args[0], args[1]
			return start, len(args) == sessionTwoArgs
		}
		args = args[sessionTwoArgs:]
	}
	return sessionStartArgs{}, false
}

// sessionStart sends the start RPC for `session start` and writes the new id to out.
func sessionStart(
	ctx context.Context,
	clock rpcretry.Clock,
	client enginev1connect.EngineClient,
	daemonSocket, socketPath string,
	args []string,
	out io.Writer,
) error {
	start, ok := parseStartArgs(args)
	if !ok {
		return sessionForm("start", sessionStartForm)
	}
	dir, err := filepath.Abs(start.dir)
	if err != nil {
		return sessionFailure("start", socketPath, err)
	}
	// The id is chosen before the first attempt, so a retry names the same session. orreryd answers a start whose id
	// it has begun with that id and starts nothing, so a start cut mid-call is retried without starting a second one.
	id, err := newRequestID()
	if err != nil {
		return sessionFailure("start", socketPath, err)
	}
	var resp *connect.Response[v1.StartResponse]
	attempt := askingAttempt(daemonSocket, func(callCtx context.Context) error {
		var callErr error
		resp, callErr = client.Start(callCtx, connect.NewRequest(&v1.StartRequest{
			Goal:    start.goal,
			Host:    start.host,
			Dir:     dir,
			Prompt:  start.prompt,
			Harness: start.harness,
			Model:   start.model,
			Id:      id,
		}))
		return errors.Join(callErr)
	})
	err = rpcretry.Do(ctx, clock, rpcretry.Unavailable, attempt)
	if err != nil {
		return sessionFailure("start", socketPath, err)
	}
	if _, err = fmt.Fprintln(out, resp.Msg.GetId()); err != nil {
		return sessionFailure("start", socketPath, fmt.Errorf("write id: %w", err))
	}
	return nil
}

// newRequestID returns a client-chosen id: 128 random bits in lowercase hex, the form orreryd takes for a session id
// and a prompt id.
func newRequestID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("mint id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// askingAttempt returns the attempt that rpcretry.Do runs for call. When call never connected to the session socket,
// the attempt also asks the daemon on daemonSocket whether sessions are on. An answer of off makes it return
// errSessionsOff, which Do does not retry. Any other outcome of the question leaves call's error as it was.
func askingAttempt(daemonSocket string, call func(context.Context) error) func(context.Context) error {
	return func(callCtx context.Context) error {
		err := call(callCtx)
		if err == nil || !rpcretry.NeverConnected(err) {
			return err
		}
		if on, askErr := askSessions(callCtx, daemonSocket); askErr == nil && !on {
			return errSessionsOff
		}
		return err
	}
}

// sessionAskTimeout bounds one sessions question in real time: its dial, its write and its read share it.
const sessionAskTimeout = time.Second

// errSessionsOff is the error of a session command whose daemon answered that sessions are off. It is not Unavailable,
// so rpcretry.Do returns it at once.
var errSessionsOff = errors.New("orreryd has sessions off")

// askSessions asks the daemon on daemonSocket whether sessions are on and returns its answer. It fails when the dial,
// the write or the read does not finish within sessionAskTimeout.
func askSessions(ctx context.Context, daemonSocket string) (on bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, sessionAskTimeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", daemonSocket)
	if err != nil {
		return false, fmt.Errorf("ask daemon: %w", err)
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	deadline, _ := ctx.Deadline()
	if err = conn.SetDeadline(deadline); err != nil {
		return false, fmt.Errorf("ask daemon: %w", err)
	}
	if err = protocol.WriteFrame(conn, protocol.HookFrame{Ask: protocol.SessionsAsk}); err != nil {
		return false, fmt.Errorf("ask daemon: %w", err)
	}
	on, err = protocol.ReadSessionsAnswer(conn)
	if err != nil {
		return false, fmt.Errorf("ask daemon: %w", err)
	}
	return on, nil
}

// sessionSay sends the say RPC for `session say ID TEXT`.
func sessionSay(
	ctx context.Context,
	clock rpcretry.Clock,
	client enginev1connect.EngineClient,
	daemonSocket, socketPath string,
	args []string,
) error {
	if len(args) != sessionTwoArgs {
		return sessionForm("say", "ID TEXT")
	}
	// The prompt id is chosen before the first attempt, so a retry sends the same prompt. orreryd sends nothing for a
	// prompt id the session has already recorded, so a say cut mid-call is retried without sending the prompt twice.
	promptID, err := newRequestID()
	if err != nil {
		return sessionFailure("say", socketPath, err)
	}
	attempt := askingAttempt(daemonSocket, func(callCtx context.Context) error {
		_, callErr := client.Say(callCtx, connect.NewRequest(&v1.SayRequest{
			Id:       args[0],
			Text:     args[1],
			PromptId: promptID,
		}))
		return errors.Join(callErr)
	})
	err = rpcretry.Do(ctx, clock, rpcretry.Unavailable, attempt)
	return sessionFailure("say", socketPath, err)
}

// sessionAnswer sends the answer RPC for `session answer ID REQUEST_ID ANSWER`.
func sessionAnswer(ctx context.Context, client enginev1connect.EngineClient, socketPath string, args []string) error {
	if len(args) != sessionThreeArgs {
		return sessionForm("answer", "ID REQUEST_ID ANSWER")
	}
	_, err := client.Answer(ctx, connect.NewRequest(&v1.AnswerRequest{
		Id:        args[0],
		RequestId: args[1],
		Answer:    args[2],
	}))
	return sessionFailure("answer", socketPath, err)
}

// sessionInterrupt sends the interrupt RPC for `session interrupt ID`.
func sessionInterrupt(
	ctx context.Context,
	client enginev1connect.EngineClient,
	socketPath string,
	args []string,
) error {
	if len(args) != sessionOneArg {
		return sessionForm("interrupt", "ID")
	}
	_, err := client.Interrupt(ctx, connect.NewRequest(&v1.InterruptRequest{Id: args[0]}))
	return sessionFailure("interrupt", socketPath, err)
}

// sessionStop sends the stop RPC for `session stop ID`.
func sessionStop(
	ctx context.Context,
	clock rpcretry.Clock,
	client enginev1connect.EngineClient,
	daemonSocket, socketPath string,
	args []string,
) error {
	if len(args) != sessionOneArg {
		return sessionForm("stop", "ID")
	}
	attempt := askingAttempt(daemonSocket, func(callCtx context.Context) error {
		_, callErr := client.Stop(callCtx, connect.NewRequest(&v1.StopRequest{Id: args[0]}))
		return errors.Join(callErr)
	})
	err := rpcretry.Do(ctx, clock, rpcretry.Unavailable, attempt)
	return sessionFailure("stop", socketPath, err)
}

// sessionSeen sends the seen RPC for `session seen ID`.
func sessionSeen(ctx context.Context, client enginev1connect.EngineClient, socketPath string, args []string) error {
	if len(args) != sessionOneArg {
		return sessionForm("seen", "ID")
	}
	_, err := client.Seen(ctx, connect.NewRequest(&v1.SeenRequest{Id: args[0]}))
	return sessionFailure("seen", socketPath, err)
}

// SessionHTTPClient returns an HTTP client whose every connection dials the unix socket at socketPath, so a socket
// nothing listens on fails every request with a dial error.
func SessionHTTPClient(socketPath string) *http.Client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			conn, err := dialer.DialContext(ctx, "unix", socketPath)
			if err != nil {
				return nil, sessionDialError{err: err}
			}
			return conn, nil
		},
	}
	return &http.Client{Transport: transport}
}

// sessionForm returns the usage error for verb given the wrong arguments. form names the arguments it takes.
func sessionForm(verb, form string) error {
	return usageError{msg: fmt.Sprintf("session %s: want %s", verb, form)}
}

// sessionFailure returns the error for verb's failure err, or nil when err is nil. A socket that cannot be dialed, and
// a daemon that answers that sessions are off, mean orreryd is not taking session commands, and the error names the
// --sessions flag that enables them.
func sessionFailure(verb, socketPath string, err error) error {
	var dialErr sessionDialError
	if errors.As(err, &dialErr) || errors.Is(err, errSessionsOff) {
		return fmt.Errorf("session %s: orreryd takes no session commands on %s; start it with --sessions",
			verb, socketPath)
	}
	return sessionRPCFailure(verb, err)
}

// sessionRPCFailure returns the error for verb's RPC failure err, or nil when err is nil. A Connect error reads with
// its message.
func sessionRPCFailure(verb string, err error) error {
	if err == nil {
		return nil
	}
	var connectErr *connect.Error
	if errors.As(err, &connectErr) {
		return fmt.Errorf("session %s: %s", verb, connectErr.Message())
	}
	return fmt.Errorf("session %s: %w", verb, err)
}

func startGoalFlag(start *sessionStartArgs, name, value string) bool {
	if start.goal == nil {
		start.goal = new(v1.GoalSpec)
	}
	g := start.goal
	switch name {
	case "--goal":
		g.Objective = value
	case "--duration":
		g.Duration = value
	case "--deadline":
		g.Deadline = value
	case "--at-limit":
		g.AtLimit = value
	case "--token-budget":
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n <= 0 {
			return false
		}
		g.TokenBudget = n
	}
	return value != ""
}
