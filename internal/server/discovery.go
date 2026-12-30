package server

import (
	"context"
	"path/filepath"

	"connectrpc.com/connect"

	engine "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	fleet "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
)

// ConversationModels asks exactly one configured node, including when that
// node is local. No provider output or host diagnostics cross on failure.
func (s hostServer) ConversationModels(
	ctx context.Context,
	req *connect.Request[v1.ConversationModelsRequest],
) (*connect.Response[v1.ConversationModelsResponse], error) {
	host := req.Msg.Host
	c := s.control
	if _, ok := c.hosts[host]; host == "" || (!ok && host != s.name) {
		return nil, listError(connect.CodeInvalidArgument, "choose a configured host")
	}
	if c.fleet == nil {
		return nil, noFleetError(host)
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	res, err := c.fleet.Call(ctx, connect.NewRequest(&fleet.HostsCallRequest{
		Host: host,
		Work: &fleet.Work{Kind: &fleet.Work_ConversationModels{ConversationModels: &fleet.ConversationModels{}}},
	}))
	if err != nil || !res.Msg.GetResult().GetOk() || res.Msg.Result.GetConversationModels() == nil {
		return nil, listError(connect.CodeUnavailable, "model inventory unavailable")
	}
	return connect.NewResponse(res.Msg.Result.GetConversationModels()), nil
}

func (s hostServer) ResolveProject(
	ctx context.Context,
	req *connect.Request[v1.ResolveProjectRequest],
) (*connect.Response[v1.ResolveProjectResponse], error) {
	host := req.Msg.Host
	if host == "" {
		return nil, listError(connect.CodeInvalidArgument, "choose a configured host")
	}
	ctx, cancel := context.WithTimeout(ctx, s.control.timeout)
	defer cancel()
	result, err := s.control.checkFolder(ctx, host, &fleet.CheckFolder{Dir: req.Msg.Dir, IncludeCheckout: true})
	if err != nil {
		return nil, err
	}
	dir := &engine.ProjectDirectory{
		Host:     host,
		Dir:      result.Folder,
		Checkout: result.CheckoutDir,
		Root:     result.CheckoutRoot,
		Checked:  true,
	}
	keys := s.projectKeys(ctx, []*engine.ProjectDirectory{dir})
	if !filepath.IsAbs(dir.Dir) || len(keys) != 1 || keys[0] == "" {
		return nil, listError(connect.CodeUnavailable, "project identity unavailable")
	}
	return connect.NewResponse(&v1.ResolveProjectResponse{Dir: dir.Dir, RepositoryId: keys[0]}), nil
}

// A failed or older projection must leave folder suggestions usable.
func (s hostServer) addCheckouts(ctx context.Context, entries []*v1.HostEntry, dirs []*engine.ProjectDirectory) {
	if len(dirs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, s.control.timeout)
	defer cancel()
	keys := s.projectKeys(ctx, dirs)
	byHost := make(map[string]*v1.HostEntry, len(entries))
	for _, entry := range entries {
		byHost[entry.Name] = entry
	}
	for i, key := range keys {
		if key != "" {
			entry := byHost[dirs[i].Host]
			entry.Checkouts = append(entry.Checkouts, &v1.ResolveProjectResponse{Dir: dirs[i].Dir, RepositoryId: key})
		}
	}
}

func (s hostServer) projectKeys(ctx context.Context, dirs []*engine.ProjectDirectory) []string {
	if s.threads == nil {
		return nil
	}
	res, err := s.threads.Project(ctx, connect.NewRequest(&engine.ProjectRequest{Directories: dirs}))
	if err != nil || len(res.Msg.DirectoryKeys) != len(dirs) {
		return nil
	}
	return res.Msg.DirectoryKeys
}
