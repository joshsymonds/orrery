package holderhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/proc"
	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/providercli"
)

// LaunchBridge runs the provider and its command queue under the same holder.
// The node owns MCP paths, credentials and the executable, including for remote starts.
func (l *Local) LaunchBridge(ctx context.Context, s Spec) (*holder.Process, error) {
	if s.Tools != nil || len(s.DisallowedTools) > 0 || s.Agents != "" {
		return nil, fmt.Errorf("%s cannot enforce Claude tool lists or inline agents", s.Harness)
	}
	if !filepath.IsAbs(s.Dir) || s.Session == "" {
		return nil, errors.New("missing session or absolute workspace")
	}
	p, err := providercli.Resolve(l.cfg.StateDir, s.Harness)
	if err != nil {
		return nil, fmt.Errorf("resolve subscription: %w", err)
	}
	exe, err := holder.Binary("")
	if err != nil {
		return nil, fmt.Errorf("locate adapter: %w", err)
	}
	socket, err := protocol.SocketPath(
		l.cfg.Socket,
		func(name string) string { v, _ := EnvironValue(l.cfg.Environ, name); return v },
	)
	if err != nil {
		return nil, fmt.Errorf("locate MCP socket: %w", err)
	}
	cfg := providercli.Config{
		Provider:     p,
		Dir:          s.Dir,
		Session:      s.Session,
		Generation:   fmt.Sprint(s.Generation),
		Model:        s.Model,
		Effort:       s.Effort,
		Resume:       s.Resume,
		Step:         s.Step,
		ReadOnly:     s.ReadOnly,
		Instructions: s.AppendSystemPrompt,
		Schema:       s.Schema,
		Orrery:       exe,
		Socket:       socket,
	}
	if checkErr := cfg.Check(); checkErr != nil {
		return nil, fmt.Errorf("check provider settings: %w", checkErr)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("encode provider settings: %w", err)
	}
	process, err := holder.Launch(ctx, holder.LaunchConfig{
		Scope:    l.cfg.Scope,
		StateDir: l.cfg.StateDir,
		Session:  s.Session,
		Child: proc.Config{
			Path: exe,
			Dir:  s.Dir,
			Args: []string{"provider-bridge"},
			Env:  append(p.Env(), providercli.ConfigEnv+"="+string(raw)),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("launch provider holder: %w", err)
	}
	return process, nil
}

// AttachBridge connects to the node adapter and waits for a confirmed session.
func AttachBridge(ctx context.Context, p session.Process, s Spec) (*session.Attached, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	driver, err := session.NewBridge(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("start %s: %w", s.Harness, err)
	}
	return &session.Attached{Driver: driver, Harness: s.Harness}, nil
}
