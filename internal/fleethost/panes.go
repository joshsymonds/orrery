package fleethost

import (
	"context"
	"fmt"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/node"
)

// WakePane types text into pane of the tmux server column server when the pane is idle, and reports whether it did. The
// host's wake_pane Work does it.
func (h *Host) WakePane(ctx context.Context, server, pane, text string) (bool, error) {
	op := fmt.Sprintf("wake pane %q", pane)
	work := &fleetv1.Work{Kind: &fleetv1.Work_WakePane{WakePane: &fleetv1.WakePane{
		Server: server,
		Pane:   pane,
		Text:   text,
	}}}
	res, err := paneCall(ctx, h, op, work)
	if err != nil {
		return false, err
	}
	return res.GetWakePane().GetWoke(), nil
}

// DeclinePane declines the open question on pane, which asks the question whose hash is questionHash, through the host's
// decline_pane Work. A refusal because the question is not open wraps node.ErrQuestionNotOpen, one because the pane is in a
// tmux mode wraps node.ErrPaneInMode, and any other refusal wraps node.ErrRefused.
func (h *Host) DeclinePane(ctx context.Context, pane, questionHash string) error {
	op := fmt.Sprintf("decline pane %q", pane)
	work := &fleetv1.Work{Kind: &fleetv1.Work_DeclinePane{DeclinePane: &fleetv1.DeclinePane{
		Pane:         pane,
		QuestionHash: questionHash,
	}}}
	res, err := call(ctx, h, op, work)
	if err != nil {
		return err
	}
	if res.GetOk() {
		return nil
	}
	switch res.GetResultCode() {
	case fleetv1.ResultCode_RESULT_CODE_QUESTION_NOT_OPEN:
		return opErr(h, op, fmt.Errorf("%w: %s", node.ErrQuestionNotOpen, res.GetDetail()))
	case fleetv1.ResultCode_RESULT_CODE_PANE_IN_MODE:
		return opErr(h, op, fmt.Errorf("%w: %s", node.ErrPaneInMode, res.GetDetail()))
	default:
		return answerErr(h, op, res)
	}
}

// Roots returns the absolute directories whose folders the host reports, as its stored heartbeat carries them.
func (h *Host) Roots(ctx context.Context) ([]string, error) {
	heartbeat, err := storedHeartbeat(ctx, h)
	if err != nil {
		return nil, err
	}
	return heartbeat.GetRoots(), nil
}

// ListPanes returns every pane of the host's tmux servers, as its stored heartbeat lists them.
func (h *Host) ListPanes(ctx context.Context) ([]*orreryv1.Pane, error) {
	heartbeat, err := storedHeartbeat(ctx, h)
	if err != nil {
		return nil, err
	}
	panes := make([]*orreryv1.Pane, 0, len(heartbeat.GetPanes()))
	for _, hostPane := range heartbeat.GetPanes() {
		panes = append(panes, hostPane.GetPane())
	}
	return panes, nil
}

// Load returns the host's load and memory use, as the newest health the host sent carries them.
func (h *Host) Load(ctx context.Context) (node.Load, error) {
	readings, err := newestReadings(ctx, h)
	if err != nil {
		return node.Load{}, err
	}
	return node.Load{LoadPercent: readings.GetLoadPercent(), MemoryPercent: readings.GetMemoryPercent()}, nil
}

// paneCall queues work in the host's inbox, and returns the Result the host gives it with the error that a failed pane op
// carries, as answerErr gives it. The error is nil when the host answered the op.
func paneCall(ctx context.Context, host *Host, op string, work *fleetv1.Work) (*fleetv1.Result, error) {
	res, err := call(ctx, host, op, work)
	if err != nil {
		return nil, err
	}
	return res, answerErr(host, op, res)
}

// answerErr returns the error that a failed Result of a pane op carries, as node.Client's answer returns the error of a
// Response with a Code: a withdrawn Work, which result_code unavailable names, matches holderhost.ErrUnreachable, and any
// other failed Result matches node.ErrRefused. A Result that succeeded has no error.
func answerErr(host *Host, op string, res *fleetv1.Result) error {
	switch {
	case res.GetOk():
		return nil
	case res.GetResultCode() == fleetv1.ResultCode_RESULT_CODE_UNAVAILABLE:
		return withdrawnErr(host, op, res.GetDetail())
	default:
		return opErr(host, op, fmt.Errorf("%w: %s", node.ErrRefused, res.GetDetail()))
	}
}

// storedHeartbeat returns the host's stored heartbeat. A host that has never been heard has none, which is an error that
// names the host.
func storedHeartbeat(ctx context.Context, host *Host) (*fleetv1.Heartbeat, error) {
	heartbeat, _, err := host.cfg.Keeper.Heartbeat(ctx, host.cfg.Name)
	if err != nil {
		return nil, fmt.Errorf("fleethost: heartbeat of %s: %w", host.cfg.Name, err)
	}
	if heartbeat == nil {
		return nil, fmt.Errorf("fleethost: host %s has never been heard", host.cfg.Name)
	}
	return heartbeat, nil
}
