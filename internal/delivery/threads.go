package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"sync"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	public "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

func schedulerID() string { return protocol.ServiceID("scheduler") }

func (c *Controller) notifyScheduler() {
	if c.ThreadChanges != nil {
		c.ThreadChanges(0, []string{schedulerID()})
	}
}

func (c *Controller) notifyShipper(repository string) {
	if c.ThreadChanges != nil && repository != "" {
		c.ThreadChanges(0, []string{projectLocation{dir: repository}.threadID()})
	}
}

// A controller repository is the exact queue identity in the agreement.
// Unmapped remote directories live in their own namespace and have no queue.
type projectLocation struct{ host, dir string }

func digestID(parts ...string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q", parts))
	return hex.EncodeToString(sum[:16])
}

func (p projectLocation) key() string      { return digestID("project", p.host, p.dir) }
func (p projectLocation) threadID() string { return protocol.ServiceID("shipper/" + p.key()) }

// Cache immutable snapshots by their database version. Listing an idle
// project never opens history, executes commands or touches release selection.
type threadIndex struct {
	sync.Mutex
	records map[string]threadRecord
}

type threadRecord struct {
	version int64
	record  *v1.DeliveryRecord
}

type projectView struct {
	location projectLocation
	lane     *v1.ShippingLane
	designs  []*state
}

type threadDirectory struct {
	projects     map[string]*projectView
	roots        map[projectLocation]projectLocation
	rows         map[string]store.ConversationProject
	repositories map[string]string
}

func (d *threadDirectory) add(p projectLocation) *projectView {
	id := p.threadID()
	if d.projects[id] == nil {
		d.projects[id] = &projectView{location: p}
	}
	return d.projects[id]
}

func (c *Controller) threadSources(ctx context.Context) (map[string]threadRecord, error) {
	idx := &c.threadIndex
	idx.Lock()
	defer idx.Unlock()
	rows, err := c.db.ServiceSources(ctx)
	if err != nil {
		return nil, fmt.Errorf("index service sources: %w", err)
	}
	next := make(map[string]threadRecord, len(rows))
	for _, row := range rows {
		if last, ok := idx.records[row.ID]; ok && last.version == row.Version {
			next[row.ID] = last
			continue
		}
		saved, ok, readErr := c.db.Delivery(ctx, row.ID)
		if readErr != nil {
			return nil, fmt.Errorf("read service source: %w", readErr)
		}
		if !ok || saved.Closed {
			continue
		}
		record := new(v1.DeliveryRecord)
		if err = proto.Unmarshal(saved.Data, record); err != nil {
			return nil, fmt.Errorf("decode service source: %w", err)
		}
		next[row.ID] = threadRecord{saved.Version, record}
	}
	idx.records = next
	return next, nil
}

func (c *Controller) directory(ctx context.Context) (*threadDirectory, error) {
	d := &threadDirectory{
		projects:     map[string]*projectView{},
		roots:        map[projectLocation]projectLocation{},
		rows:         map[string]store.ConversationProject{},
		repositories: map[string]string{},
	}
	sources, err := c.threadSources(ctx)
	if err != nil {
		return nil, err
	}
	d.indexSources(c, sources)
	rows, err := c.db.ConversationProjects(ctx)
	if err != nil {
		return nil, fmt.Errorf("read projects: %w", err)
	}
	for _, row := range rows {
		loc := c.location(row.Host, row.Dir)
		if row.Kind == store.KindService {
			d.rows[row.ID] = row
			if row.ID != schedulerID() && loc.threadID() == row.ID {
				d.add(loc)
			}
			continue
		}
		if loc.dir == "" {
			continue
		}
		root := d.resolve(loc)
		d.add(root)
		d.repositories[row.ID] = root.key()
	}
	return d, nil
}

func (c *Controller) location(host, dir string) projectLocation {
	if host == c.host {
		host = ""
	}
	return projectLocation{host, dir}
}

func (d *threadDirectory) resolve(p projectLocation) projectLocation {
	if !filepath.IsAbs(p.dir) {
		return p
	}
	for at := p; ; at.dir = filepath.Dir(at.dir) {
		if root, ok := d.roots[at]; ok {
			return root
		}
		if at.host == "" {
			if view := d.projects[at.threadID()]; view != nil && (view.lane != nil || len(view.designs) > 0) {
				return at
			}
			if root := workspace.ProjectRoot(at.dir); root != "" {
				return projectLocation{dir: root}
			}
		}
		if filepath.Dir(at.dir) == at.dir {
			return p
		}
	}
}

func (p *projectView) status(c *Controller) string {
	if p.location.host != "" {
		return "Unconfigured · no repository mapping on this host"
	}
	l := &lane{ShippingLane: &v1.ShippingLane{Repository: p.location.dir}, id: laneID(p.location.dir)}
	if p.lane != nil {
		l.ShippingLane = proto.CloneOf(p.lane)
	}
	l.adopt(p.designs)
	for _, s := range p.designs {
		s.project = l.projectMandate()
	}
	return c.shipperStatus(l, p.designs)
}

func (c *Controller) roleRow(d *threadDirectory, id string) *public.HeadlessSession {
	r := d.rows[id]
	stamp := func(text string) int64 {
		unix, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return 0
		}
		return unix
	}
	row := &public.HeadlessSession{
		Id:          id,
		Host:        c.host,
		State:       r.State,
		Changed:     stamp(r.Changed),
		Seen:        stamp(r.Seen),
		Started:     r.Started,
		NewestReply: r.NewestReplyAt,
		Summary:     r.LatestReply,
	}
	if row.State == "" {
		row.State = "idle"
	}
	return row
}

// Project serves the read-only private projection. A missing conversation has
// a virtual empty transcript until Inbox.Send admits the first owner turn.
func (c *Controller) Project(
	ctx context.Context,
	req *connect.Request[v1.ProjectRequest],
) (*connect.Response[v1.ProjectResponse], error) {
	d, err := c.directory(ctx)
	if err != nil {
		return nil, refuse(connect.CodeUnavailable, "service status unavailable")
	}
	out := &v1.ProjectResponse{Repositories: d.repositories}
	id := req.Msg.Id
	if id != "" {
		out.Repositories = map[string]string{id: d.repositories[id]}
	}
	if id == "" || id == schedulerID() {
		row := c.roleRow(d, schedulerID())
		row.Label, row.Headline, row.ServiceRole = "Scheduler", "Scheduler", "scheduler"
		summary, hosts, readErr := c.schedulerStatus(ctx)
		if readErr != nil {
			summary = "Scheduling status unavailable"
			hosts = nil
		}
		row.RoleStatus = summary
		for _, h := range hosts {
			row.SchedulerHosts = append(row.SchedulerHosts, &public.SchedulerHostStatus{Name: h.Name, Status: h.Status})
		}
		out.Threads = append(out.Threads, row)
	}
	for _, key := range slices.Sorted(maps.Keys(d.projects)) {
		if id != "" && key != id {
			continue
		}
		p := d.projects[key]
		row := c.roleRow(d, key)
		row.Label, row.Headline, row.ServiceRole = shipper, shipper, "shipper"
		row.Dir, row.RepositoryId = p.location.dir, p.location.key()
		if p.location.host != "" {
			row.Host = p.location.host
		}
		row.RoleStatus = p.status(c)
		out.Threads = append(out.Threads, row)
	}
	return connect.NewResponse(out), nil
}

func (d *threadDirectory) indexSources(c *Controller, sources map[string]threadRecord) {
	for _, id := range slices.Sorted(maps.Keys(sources)) {
		r := sources[id]
		if l := r.record.Lane; l != nil && id == laneID(l.Repository) {
			d.add(projectLocation{dir: l.Repository}).lane = l
			continue
		}
		design := r.record.Design
		if len(design.GetAgreements()) == 0 {
			continue
		}
		s := &state{controller: c, id: id, Design: design, record: r.record, version: r.version}
		repo := projectLocation{dir: s.agreement().Repository}
		if repo.dir == "" {
			continue
		}
		p := d.add(repo)
		p.designs = append(p.designs, s)
		for _, inv := range design.Invocations {
			if inv.Workspace != "" {
				d.roots[c.location(inv.Host, inv.Workspace)] = repo
			}
		}
	}
}
