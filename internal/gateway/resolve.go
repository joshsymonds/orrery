package gateway

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/llmroutes"
)

// ErrNoContext is returned when the route registry holds no context a request names.
var ErrNoContext = errors.New("gateway: no such context")

// contextPrefix is how a request names the context it wants: /ctx/work/v1/messages asks the work context for
// /v1/messages.
const contextPrefix = "/ctx"

// anthropicBaseURLEnv is the environment variable that names the base URL a Claude process sends its requests to.
const anthropicBaseURLEnv = "ANTHROPIC_BASE_URL"

// directoryScheme is the scheme of the base URL an orrery call names its directory in.
const directoryScheme = "http"

// directoryPrefix is how an orrery call names the directory of its conversation: /dir/<escaped directory> leads a
// request path, before any /ctx/<name>.
const directoryPrefix = "/dir/"

// Observation is the identity a marked subagent's request reports: the agent id and agent type that Claude Code sends
// in its x-claude-code-agent-id and x-claude-code-agent-type headers.
type Observation struct {
	// AgentID is the value of the x-claude-code-agent-id header.
	AgentID string

	// AgentType is the value of the x-claude-code-agent-type header.
	AgentType string
}

// Resolution is the seat one request goes through: the context the request resolved to, the seat that context chose,
// and the selector that chose it.
type Resolution struct {
	// Context is the route context the request resolved to.
	Context llmroutes.Context

	// SeatID is the id of the seat the request goes through.
	SeatID string

	// Seat is the seat the request goes through.
	Seat llmroutes.Seat

	// Selector is the model or agent type binding that chose SeatID, or empty when the context's default seat or the
	// subagents' default seat did.
	Selector string

	// Subagent is whether the subagent routing chose SeatID.
	Subagent bool
}

// SplitContext separates the context a request path names from the path the upstream receives. A path that begins
// with /ctx/<name> names the context <name>, and rest is the path after that prefix; a path that is only /ctx/<name>
// continues as /. Any other path names no context, so name is empty and rest is the path itself.
func SplitContext(path string) (name, rest string) {
	after, found := strings.CutPrefix(path, contextPrefix)
	if !found || (after != "" && !strings.HasPrefix(after, "/")) {
		return "", path
	}
	segment, tail, _ := strings.Cut(strings.TrimPrefix(after, "/"), "/")
	if segment == "" {
		return "", path
	}
	return segment, "/" + tail
}

// SplitDirectory separates the directory segment a request path leads with from the path after it. A path that begins
// with /dir/<escaped> names a directory: escaped is that segment as it arrived, which url.PathEscape made of the
// directory, so a slash inside the directory never ends the segment, and rest is the path after the segment, which
// keeps any /ctx/<name> prefix. A path that is only /dir/<escaped> continues as /. Any other path names no directory, so
// ok is false and rest is the path itself.
func SplitDirectory(requestPath string) (escaped, rest string, ok bool) {
	after, found := strings.CutPrefix(requestPath, directoryPrefix)
	if !found {
		return "", requestPath, false
	}
	segment, tail, _ := strings.Cut(after, "/")

	return segment, "/" + tail, true
}

// DirectoryBaseURL returns the base URL an orrery call about a conversation in dir sends its requests to: baseURL with
// the /dir/<escaped dir> segment ahead of its own path, so that the gateway resolves the call by dir. The segment is
// added only to an http base URL on a loopback host, since the gateway honors it only from a loopback peer, and only
// for an absolute dir. Any other base URL, and any other dir, is returned as it is, as is an empty base URL.
func DirectoryBaseURL(baseURL, dir string) string {
	if !path.IsAbs(dir) {
		return baseURL
	}
	base, err := url.Parse(baseURL)
	if err != nil || base.Scheme != directoryScheme || !isLoopbackHost(base.Hostname()) {
		return baseURL
	}
	directed := base.Scheme + "://" + base.Host + directoryPrefix + url.PathEscape(dir) + base.EscapedPath()
	if base.RawQuery != "" {
		directed += "?" + base.RawQuery
	}

	return directed
}

// NameDirectory returns the base URL and the env an orrery call about a conversation in dir runs with: baseURL with its
// directory named as DirectoryBaseURL names it, and env with its ANTHROPIC_BASE_URL set to that same URL, so that the
// call's settings and its process name one base URL. Both are returned unchanged when DirectoryBaseURL leaves baseURL as
// it is.
func NameDirectory(baseURL string, env map[string]string, dir string) (string, map[string]string) {
	directed := DirectoryBaseURL(baseURL, dir)
	if directed == baseURL {
		return baseURL, env
	}
	named := make(map[string]string, len(env)+1)
	maps.Copy(named, env)
	named[anthropicBaseURLEnv] = directed

	return directed, named
}

// isLoopbackHost reports whether host, a host name or an IP address without its port, is the loopback host. The gateway
// listens on 127.0.0.1, so a peer that reaches it from localhost is a loopback peer.
func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}

// Resolve selects the seat a request goes through. contextName names the route context, and empty means
// reg.DefaultContext. model is the model the request names, and obs is the identity of a marked subagent's request, or
// nil for any other request. It returns ErrNoContext when reg holds no context the request names.
func Resolve(reg llmroutes.Registry, contextName, model string, obs *Observation) (Resolution, error) {
	if contextName == "" {
		contextName = reg.DefaultContext
	}
	ctx, ok := findContext(reg.Contexts, contextName)
	if !ok {
		return Resolution{}, fmt.Errorf("%w: %q", ErrNoContext, contextName)
	}
	seatID, selector, subagent := choose(ctx, model, obs)
	seat, ok := findSeat(reg.Seats, seatID)
	if !ok {
		return Resolution{}, fmt.Errorf("gateway: context %q names seat %q, which is not defined", ctx.ID, seatID)
	}
	return Resolution{
		Context:  cloneContext(ctx),
		SeatID:   seatID,
		Seat:     cloneSeat(seat),
		Selector: selector,
		Subagent: subagent,
	}, nil
}

// servedBy returns res with the seat named seatID in place of the seat it went through, for a request whose account is
// billed: the billed account's seat serves it, and no binding chose that seat. It returns an error when reg defines no
// seat named seatID.
func servedBy(reg llmroutes.Registry, res Resolution, seatID string) (Resolution, error) {
	seat, ok := findSeat(reg.Seats, seatID)
	if !ok {
		return Resolution{}, fmt.Errorf("gateway: billed account names seat %q, which is not defined", seatID)
	}
	res.SeatID = seatID
	res.Seat = cloneSeat(seat)
	res.Selector = ""
	res.Subagent = false

	return res, nil
}

// choose returns the id of the seat a request goes through, the selector that chose it, and whether subagent routing
// chose it, in patchbay's precedence. The context's exact model binding comes first for every request, so a subagent
// that inherits a public selector's model goes through that selector's seat. A marked subagent the binding does not
// take is routed by its context's Subagents when the context has them, and any other request takes the context's
// default seat.
func choose(ctx llmroutes.Context, model string, obs *Observation) (seatID, selector string, subagent bool) {
	if id, ok := ctx.Models[model]; ok {
		return id, model, false
	}
	if obs != nil && ctx.Subagents != nil {
		return chooseSubagent(*ctx.Subagents, model, obs.AgentType)
	}
	return ctx.DefaultSeat, "", false
}

// chooseSubagent takes the agent type binding first, then the subagent model binding, then the subagents' default seat.
func chooseSubagent(subagents llmroutes.Subagents, model, agentType string) (seatID, selector string, subagent bool) {
	if agentType != "" {
		if id, ok := subagents.AgentTypes[agentType]; ok {
			return id, agentType, true
		}
	}
	if id, ok := subagents.Models[model]; ok {
		return id, model, true
	}
	return subagents.DefaultSeat, "", true
}

// findContext returns the context with the given id.
func findContext(contexts []llmroutes.Context, id string) (llmroutes.Context, bool) {
	for _, ctx := range contexts {
		if ctx.ID == id {
			return ctx, true
		}
	}
	return llmroutes.Context{}, false
}

// findSeat returns the seat with the given id.
func findSeat(seats []llmroutes.Seat, id string) (llmroutes.Seat, bool) {
	for _, seat := range seats {
		if seat.ID == id {
			return seat, true
		}
	}
	return llmroutes.Seat{}, false
}

// cloneContext copies the bindings and subagent policy of a context, so a Resolution does not alias the registry it
// was resolved from.
func cloneContext(ctx llmroutes.Context) llmroutes.Context {
	ctx.Models = maps.Clone(ctx.Models)
	if ctx.Subagents != nil {
		subagents := *ctx.Subagents
		subagents.AgentTypes = maps.Clone(subagents.AgentTypes)
		subagents.Models = maps.Clone(subagents.Models)
		ctx.Subagents = &subagents
	}
	return ctx
}

// cloneSeat copies the beta list of a seat, so that appending to a Resolution's seat cannot write into the registry.
func cloneSeat(seat llmroutes.Seat) llmroutes.Seat {
	seat.StripBetas = slices.Clone(seat.StripBetas)
	return seat
}
