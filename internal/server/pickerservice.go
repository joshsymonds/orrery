package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/open"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// proposeNotFoundMessage and proposeBadRequestMessage are the messages Picker.Propose answers a nil picker and blank
// text with, the messages Picker.Ask answers them with too.
const (
	proposeNotFoundMessage   = "404 page not found"
	proposeBadRequestMessage = "bad request"
)

// pickerServer answers orrery.v1.Picker with the configuration, token store, tmux client, Hosts client and clock. Ask
// lists the rows over the controller's tmux. Run carries each action out on the controller, named name, through its
// inbox on fleet. Propose ranks its proposals over the controller and each of hosts that is online by the health it
// last sent, read from reader.
type pickerServer struct {
	picker func() (open.Config, error)
	tokens *pickerTokens
	tmux   *tmuxctl.Client
	fleet  fleetv1connect.HostsClient
	reader *store.Reader
	now    func() time.Time
	name   string
	hosts  []string
}

// newPickerHandler returns the path and handler that serve Picker over the configuration, token store, tmux client,
// Hosts client, store reader and clock it is given. The controller is named name, and hosts are the orrery names of the
// other hosts a proposal may place a session on, whose health and heartbeats reader holds.
func newPickerHandler(
	picker func() (open.Config, error),
	tokens *pickerTokens,
	tmux *tmuxctl.Client,
	fleet fleetv1connect.HostsClient,
	reader *store.Reader,
	now func() time.Time,
	name string,
	hosts []string,
	opts ...connect.HandlerOption,
) (string, http.Handler) {
	answers := pickerServer{
		picker: picker, tokens: tokens, tmux: tmux, fleet: fleet, reader: reader, now: now, name: name, hosts: hosts,
	}
	return orreryv1connect.NewPickerHandler(answers, opts...)
}

// Ask answers Picker.Ask with the rows askPicker returns.
func (s pickerServer) Ask(
	ctx context.Context,
	req *connect.Request[v1.AskRequest],
) (*connect.Response[v1.AskResponse], error) {
	answer, err := askPicker(ctx, s.picker, s.tokens, s.tmux, s.now, req.Msg.GetText())
	if err != nil {
		return nil, connectError(err)
	}
	rows := make([]*v1.PickerRow, 0, len(answer.Rows))
	for _, row := range answer.Rows {
		rows = append(rows, &v1.PickerRow{
			Token:  row.Token,
			Kind:   row.Kind,
			Dir:    row.Dir,
			Pane:   row.Pane,
			Label:  row.Label,
			Note:   row.Note,
			Prompt: row.Prompt,
		})
	}
	return connect.NewResponse(&v1.AskResponse{Rows: rows}), nil
}

// Run answers Picker.Run with the pane runPicker returns.
func (s pickerServer) Run(
	ctx context.Context,
	req *connect.Request[v1.RunRequest],
) (*connect.Response[v1.RunResponse], error) {
	pane, err := runPicker(ctx, s.tokens, s.fleet, s.name, s.now, req.Msg.GetToken())
	if err != nil {
		return nil, pickerRunError(err)
	}
	return connect.NewResponse(&v1.RunResponse{Pane: pane}), nil
}

// Propose answers Picker.Propose with the proposals propose returns, best first, each with its host and directory.
func (s pickerServer) Propose(
	ctx context.Context,
	req *connect.Request[v1.ProposeRequest],
) (*connect.Response[v1.ProposeResponse], error) {
	proposals, err := s.propose(ctx, req.Msg.GetText())
	if err != nil {
		return nil, connectError(err)
	}
	answer := make([]*v1.StartProposal, 0, len(proposals))
	for _, proposal := range proposals {
		answer = append(answer, &v1.StartProposal{Host: proposal.Host, Dir: proposal.Dir})
	}
	return connect.NewResponse(&v1.ProposeResponse{Proposals: answer}), nil
}

// propose returns the proposals open.Propose ranks for text over the hosts that choices reads. A nil picker is a 404,
// blank text a 400, and a failure of the configuration, the choices or the model a 502 with its reason.
func (s pickerServer) propose(ctx context.Context, text string) ([]open.Proposal, error) {
	if s.picker == nil {
		return nil, routeError{status: http.StatusNotFound, message: proposeNotFoundMessage}
	}
	if strings.TrimSpace(text) == "" {
		return nil, routeError{status: http.StatusBadRequest, message: proposeBadRequestMessage}
	}
	cfg, err := s.picker()
	if err != nil {
		return nil, routeError{status: http.StatusBadGateway, message: err.Error()}
	}
	choices, err := s.choices(ctx)
	if err != nil {
		return nil, routeError{status: http.StatusBadGateway, message: err.Error()}
	}
	proposals, err := open.Propose(ctx, cfg.Claude, text, choices)
	if err != nil {
		return nil, routeError{status: http.StatusBadGateway, message: err.Error()}
	}
	return proposals, nil
}

// choices returns the hosts a proposal may place a session on: the controller first, with its folders and roots from
// its stored heartbeat and its load from its stored health, then each of s.hosts whose newest health fleetctl.Online
// counts as heard, in order. A host's load and memory are those of its health's readings, and a remote host's folders
// are those of its stored heartbeat, none when it has none. A host with no health, or one whose newest health is not
// online, is no choice, except the controller, which always counts: with no health or heartbeat it proposes no load and
// no folder. A store that cannot be read fails the call.
func (s pickerServer) choices(ctx context.Context) ([]open.HostChoice, error) {
	reports, err := hostReports(ctx, s.reader)
	if err != nil {
		return nil, err
	}
	healths, err := hostHealths(ctx, s.reader)
	if err != nil {
		return nil, err
	}
	now := s.now()
	controllerReport := reports[s.name]
	controller := open.HostChoice{Name: s.name, Folders: slices.Concat(
		controllerReport.heartbeat.GetFolders(), controllerReport.heartbeat.GetRoots())}
	if health, ok := healths[s.name]; ok {
		controller.LoadPercent = health.readings.GetLoadPercent()
		controller.MemoryPercent = health.readings.GetMemoryPercent()
	}
	choices := []open.HostChoice{controller}
	for _, host := range s.hosts {
		health, ok := healths[host]
		if !ok || !fleetctl.Online(health.received, now) {
			continue
		}
		report := reports[host]
		choices = append(choices, open.HostChoice{
			Name:          host,
			LoadPercent:   health.readings.GetLoadPercent(),
			MemoryPercent: health.readings.GetMemoryPercent(),
			Folders:       report.heartbeat.GetFolders(),
		})
	}
	return choices, nil
}

// pickerRunError returns the Connect error of a Picker.Run failure. Its 409, no tmux server, is failed_precondition
// as the table of docs/reference.md gives it; connectError answers every 409 as aborted, which is SendKeys' code.
func pickerRunError(err error) *connect.Error {
	var route routeError
	if errors.As(err, &route) && route.status == http.StatusConflict {
		return connect.NewError(connect.CodeFailedPrecondition, errors.New(route.message))
	}
	return connectError(err)
}
