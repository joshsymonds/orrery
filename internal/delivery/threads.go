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

	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	public "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/store"
)

func schedulerID() string { return protocol.ServiceID("scheduler") }

func (c *Controller) notifyScheduler() {
	if c.ThreadChanges != nil {
		c.ThreadChanges(0, []string{schedulerID()})
	}
}

func (c *Controller) notifyShipper(repository string) {
	if c.ThreadChanges != nil && repository != "" {
		c.ThreadChanges(0, []string{localProject(repository).threadID()})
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
	records    map[string]threadRecord
	discovered map[string]projectLocation
	changes    sync.Map
	addresses  map[string]projectLocation
	workspaces map[string]map[projectLocation]string
	checkouts  map[string]map[string]string // last reported checkout roots by host
	timers     map[string]roleTimer
	stopped    bool
}

type threadRecord struct {
	version int64
	record  *v1.DeliveryRecord
	closed  bool
}

type projectView struct {
	location    projectLocation
	repository  string
	conflicting bool
	queues      []string
	lane        *v1.ShippingLane
	designs     []*state
	members     []string // original receipt targets of materialized Shippers
	latest      store.ConversationProject
	listed      bool // An open pane or a pending schedule also puts this project in the inbox.
}

type threadDirectory struct {
	retained     map[projectLocation]map[string]string
	originals    checkoutOrigins // original checkouts by retained repository, including closed Designs
	projects     map[string]*projectView
	aliases      map[string]projectLocation
	roots        map[projectLocation]projectLocation
	checkouts    map[string]map[string]string
	rows         map[string]store.ConversationProject
	repositories map[string]string
	directors    map[string]string
	panes        map[string]string
	resolved     map[projectLocation]projectLocation
}

func (d *threadDirectory) add(p projectLocation) *projectView {
	id := p.threadID()
	if d.projects[id] == nil {
		d.projects[id] = &projectView{location: p, repository: p.dir}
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
		if !ok {
			continue
		}
		record := new(v1.DeliveryRecord)
		if err = proto.Unmarshal(saved.Data, record); err != nil {
			return nil, fmt.Errorf("decode service source: %w", err)
		}
		if saved.Closed {
			// A closed Design retains workspace and conversation associations.
			// Never project its obligations or put it back into reconciliation.
			record = workspaceRecord(record)
		}
		next[row.ID] = threadRecord{saved.Version, record, saved.Closed}
		// Only the first projection supplies a baseline. Later reads can
		// observe a newly committed workspace before notifyDesign runs.
		if idx.records == nil {
			idx.seedWorkspaces(c, row.ID, record.Design)
		}
	}
	idx.records = next
	return next, nil
}

func workspaceRecord(record *v1.DeliveryRecord) *v1.DeliveryRecord {
	design := record.GetDesign()
	d := &v1.Design{DirectorSession: design.GetDirectorSession()}
	if agreements := design.GetAgreements(); len(agreements) > 0 {
		d.Agreements = []*v1.AgreeRequest{{Repository: agreements[len(agreements)-1].Repository}}
		d.Checkout = design.Checkout
		for _, inv := range design.Invocations {
			if inv.Workspace != "" {
				d.Invocations = append(d.Invocations, &v1.Invocation{Host: inv.Host, Workspace: inv.Workspace})
			}
		}
	}
	return &v1.DeliveryRecord{Design: d, Conversation: record.Conversation}
}

func (c *Controller) directory(ctx context.Context) (*threadDirectory, error) {
	return c.projectDirectory(ctx, "", false)
}

func (c *Controller) projectDirectory(ctx context.Context, id string, panesOnly bool) (*threadDirectory, error) {
	// An ordinary conversation can predate the reservation of role IDs.
	// Its stored kind determines whether a targeted read needs host roots.
	shipperID := id != schedulerID() && protocol.ServiceThread(id)
	var rows []store.ConversationProject
	if !panesOnly {
		var err error
		rows, err = c.db.ConversationProjects(ctx, id, shipperID)
		if err != nil {
			return nil, fmt.Errorf("read projects: %w", err)
		}
	}
	ordinary := id != "" &&
		slices.ContainsFunc(
			rows,
			func(r store.ConversationProject) bool { return r.ID == id && r.Kind == store.KindEngine },
		)
	if id == schedulerID() && !ordinary {
		d := &threadDirectory{rows: map[string]store.ConversationProject{}}
		d.indexRows(c, rows)
		return d, nil
	}
	c.threadIndex.remember(c, rows)
	sources, err := c.threadSources(ctx)
	if err != nil {
		return nil, err
	}
	d, err := c.hostDirectory(ctx, sources, id == "")
	if err != nil {
		return nil, err
	}
	if panesOnly {
		return d, nil
	}
	if id == "" {
		schedules, scheduleErr := c.db.PendingScheduleProjects(ctx)
		if scheduleErr != nil {
			return nil, fmt.Errorf("index scheduled checkouts: %w", scheduleErr)
		}
		for _, schedule := range schedules {
			d.addAddress(c.location(schedule.ProjectHost, schedule.ProjectDir)).listed = true
		}
	}
	d.indexRows(c, rows)
	d.indexDirectors(id, sources)
	return c.discoverShippers(ctx, d, id, shipperID && !ordinary)
}

// Require the actual Director binding, an agreeing origin and an ordinary
// session in this projection. Neither a title nor an origin alone suffices.
func (d *threadDirectory) indexDirectors(target string, sources map[string]threadRecord) {
	if target != "" {
		return
	}
	d.directors = make(map[string]string)
	for designID, source := range sources {
		session := source.record.GetDesign().GetDirectorSession()
		if session != "" && session == source.record.Conversation && !protocol.DeliverySession(session) &&
			d.repositories[session] != "" {
			d.directors[designID] = session
		}
	}
}

// Only virtual unconfigured Shippers need a reverse lookup. A restart
// can lose this index, but never the address of a materialized thread.
func (c *Controller) discoverShippers(
	ctx context.Context,
	d *threadDirectory,
	id string,
	virtual bool,
) (*threadDirectory, error) {
	idx := &c.threadIndex
	if id == "" {
		found := make(map[string]projectLocation, len(d.projects))
		for key, p := range d.projects {
			found[key] = p.location
		}
		idx.Lock()
		idx.discovered = found
		idx.Unlock()
	} else if virtual && d.shipper(id) == nil {
		idx.Lock()
		p, ok := idx.discovered[id]
		idx.Unlock()
		if !ok {
			return c.directory(ctx)
		}
		d.addAddress(p)
	}
	return d, nil
}

func (c *Controller) hostDirectory(
	ctx context.Context,
	sources map[string]threadRecord,
	panes bool,
) (*threadDirectory, error) {
	d := &threadDirectory{
		checkouts:    map[string]map[string]string{},
		retained:     map[projectLocation]map[string]string{},
		originals:    checkoutOrigins{},
		projects:     map[string]*projectView{},
		aliases:      map[string]projectLocation{},
		roots:        map[projectLocation]projectLocation{},
		rows:         map[string]store.ConversationProject{},
		repositories: map[string]string{},
		panes:        map[string]string{},
		resolved:     map[projectLocation]projectLocation{},
	}
	d.indexSources(c, sources)
	if failure := d.indexHosts(ctx, c, panes); failure != nil {
		return nil, failure
	}
	return d, nil
}

// A host report can group its own checkouts but cannot grant access to a
// controller queue. Only a recorded invocation binds a remote workspace.
func (d *threadDirectory) indexHosts(ctx context.Context, c *Controller, panes bool) error {
	reports, err := c.db.HostReports(ctx)
	if err != nil {
		return fmt.Errorf("read reported workspaces: %w", err)
	}
	for _, report := range reports {
		var hb fleetv1.Heartbeat
		if proto.Unmarshal(report.Heartbeat, &hb) != nil {
			continue
		}
		if report.Host != c.host && report.Host != "" {
			d.indexRetained(report.Host, &hb)
			d.checkouts[report.Host] = hb.Checkouts
		}
		if panes {
			for _, entry := range hb.Panes {
				dir := entry.GetPane().GetCwd()
				if dir == "" {
					continue
				}
				p := d.addAddress(c.location(report.Host, dir))
				p.listed = true
				d.panes[report.Host+"\x00"+dir] = p.location.key()
			}
		}
	}
	return nil
}

func (c *Controller) location(host, dir string) projectLocation {
	if host == c.host {
		host = ""
	}
	return projectLocation{host, dir}
}

func localProject(dir string) projectLocation {
	if root := workspace.ProjectRoot(dir); root != "" {
		dir = root
	}
	return projectLocation{dir: dir}
}

func (d *threadDirectory) resolve(p projectLocation) projectLocation {
	if result, ok := d.resolved[p]; ok {
		return result
	}
	result := d.root(p)
	d.resolved[p] = result
	return result
}

func (d *threadDirectory) root(p projectLocation) projectLocation {
	if !filepath.IsAbs(p.dir) {
		return p
	}
	for at := p; ; at.dir = filepath.Dir(at.dir) {
		if root, ok := d.roots[at]; ok {
			return root
		}
		if root := d.checkouts[at.host][at.dir]; filepath.IsAbs(root) {
			return d.remoteRoot(at, root)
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
	if p.conflicting {
		return p.queueChoices()
	}
	l := &lane{ShippingLane: &v1.ShippingLane{Repository: p.repository}, id: laneID(p.repository)}
	if p.lane != nil {
		l.ShippingLane = proto.CloneOf(p.lane)
	}
	l.adopt(p.designs)
	c.armRole(p.location.threadID(), l, p.designs)
	for _, s := range p.designs {
		s.project = l.projectMandate()
	}
	status := c.shipperStatus(l, p.designs)
	if len(p.designs) == 0 && p.lane == nil {
		status += " · Ask here about delivery defaults and Scheduler preferences"
	}
	return status
}

func (c *Controller) roleRow(id string, r store.ConversationProject) *public.HeadlessSession {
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
	if len(req.Msg.Directories) != 0 {
		return c.directoryKeys(ctx, req.Msg.Directories)
	}
	id := req.Msg.Id
	d, err := c.projectDirectory(ctx, id, req.Msg.PanesOnly)
	if err != nil && id == "" && !req.Msg.PanesOnly {
		// A damaged shipping record cannot hide the fleet conversation.
		d, err = c.projectDirectory(ctx, schedulerID(), false)
	}
	if err != nil {
		return nil, refuse(connect.CodeUnavailable, "service status unavailable")
	}
	out := &v1.ProjectResponse{Repositories: d.repositories, Directors: d.directors}
	if req.Msg.PanesOnly {
		return connect.NewResponse(&v1.ProjectResponse{PaneRepositories: d.panes}), nil
	}
	if id == "" || id == schedulerID() {
		row := c.roleRow(schedulerID(), d.rows[schedulerID()])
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
	if id == "" {
		for _, key := range d.activeProjects(req.Msg.ActiveSessionIds) {
			out.Threads = append(out.Threads, c.shipperRow(d, key, d.projects[key]))
		}
	} else if p := d.shipper(id); p != nil {
		out.HistoryIds = p.historyIDs(id)
		out.Threads = append(out.Threads, c.shipperRow(d, id, p))
	}
	return connect.NewResponse(out), nil
}

// Resolve folder suggestions and manual paths without listing conversations,
// creating virtual threads or changing the controller's discovery index.
func (c *Controller) directoryKeys(
	ctx context.Context,
	dirs []*v1.ProjectDirectory,
) (*connect.Response[v1.ProjectResponse], error) {
	sources, err := c.threadSources(ctx)
	if err != nil {
		return nil, refuse(connect.CodeUnavailable, "project identity unavailable")
	}
	d, err := c.hostDirectory(ctx, sources, false)
	if err != nil {
		return nil, refuse(connect.CodeUnavailable, "project identity unavailable")
	}
	out := new(v1.ProjectResponse)
	for _, dir := range dirs {
		at := c.location(dir.Host, dir.Dir)
		out.DirectoryKeys = append(out.DirectoryKeys, d.directoryRoot(at, dir).key())
	}
	return connect.NewResponse(out), nil
}

// Keep all addresses for history and direct reads. A saved Shipper or
// an idle queue alone must not create a project in the inbox.
func (d *threadDirectory) activeProjects(sessions []string) []string {
	active := make(map[string]bool, len(sessions))
	for _, id := range sessions {
		active[d.repositories[id]] = true
	}
	var keys []string
	for key, p := range d.projects {
		if p.listed || len(p.designs) > 0 || active[p.location.key()] ||
			slices.ContainsFunc(p.lane.GetBatches(), unfinished) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

func (c *Controller) shipperRow(d *threadDirectory, id string, p *projectView) *public.HeadlessSession {
	r := d.rows[id]
	if p.latest.ID != "" && r.State != "working" {
		r = p.latest
	}
	row := c.roleRow(id, r)
	row.Label, row.Headline, row.ServiceRole = shipper, shipper, "shipper"
	row.Dir, row.RepositoryId = p.location.dir, p.location.key()
	if p.location.host != "" {
		row.Host = p.location.host
	}
	row.RoleStatus = p.status(c)
	return row
}

// The display key follows the physical checkout. The exact path in the
// agreement remains the sole identity used to read or change a queue.
func (d *threadDirectory) queue(repository string) *projectView {
	p := d.add(localProject(repository))
	if (p.lane != nil || len(p.designs) > 0) && p.repository != repository {
		p.conflicting = true
	}
	if !slices.Contains(p.queues, repository) {
		p.queues = append(p.queues, repository)
	}
	p.repository = repository
	return p
}

func (d *threadDirectory) indexSources(c *Controller, sources map[string]threadRecord) {
	ids := slices.Sorted(maps.Keys(sources))
	for _, id := range ids {
		r := sources[id]
		if l := r.record.Lane; l != nil && id == laneID(l.Repository) {
			d.queue(l.Repository).lane = l
			continue
		}
		design := r.record.Design
		if len(design.GetAgreements()) == 0 {
			continue
		}
		s := &state{controller: c, id: id, Design: design, record: r.record, version: r.version}
		repo := s.agreement().Repository
		if repo != "" && !r.closed {
			p := d.queue(repo)
			p.designs = append(p.designs, s)
		}
	}
	// A reused workspace is ambiguous if the records disagree. Never
	// let iteration order choose which project inherits its conversation.
	for _, id := range ids {
		r := sources[id]
		d.indexWorkspaces(c, r)
		d.indexRetainedSource(c, r.record.Design)
	}
}

// Keep checkout provenance separate from live work and address discovery.
// A targeted Shipper read needs only this part of the directory.
type checkoutOrigins map[string][]*v1.ProjectCheckout

func (origins checkoutOrigins) index(c *Controller, design *v1.Design) (projectLocation, string, bool) {
	loc, repo, ok := c.checkoutLocation(design)
	if ok {
		origins[repo] = append(origins[repo], design.Checkout)
	}
	return loc, repo, ok
}

func (d *threadDirectory) indexRetainedSource(c *Controller, design *v1.Design) {
	if loc, repo, ok := d.originals.index(c, design); ok {
		if loc.host == "" {
			if workspace.CheckoutID(loc.dir) == design.Checkout.CheckoutId {
				d.mapWorkspace(loc, localProject(repo))
			}
			return
		}
		if d.retained[loc] == nil {
			d.retained[loc] = map[string]string{}
		}
		d.retained[loc][design.Checkout.CheckoutId] = repo
	}
}

// A discovery can refine an address after the first send. Keep the original
// events and receipts in place. Only the resolved project appears in List.
func (d *threadDirectory) addAddress(loc projectLocation) *projectView {
	p := d.add(d.resolve(loc))
	if p.location != loc {
		d.aliases[loc.threadID()] = loc
	}
	return p
}

func (d *threadDirectory) shipper(id string) *projectView {
	if p := d.projects[id]; p != nil {
		return p
	}
	if loc, ok := d.aliases[id]; ok {
		return d.projects[d.resolve(loc).threadID()]
	}
	return nil
}

func (p *projectView) historyIDs(id string) []string {
	ids := append(slices.Clone(p.members), id, p.location.threadID())
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) == 1 {
		return nil
	}
	return ids
}

func (d *threadDirectory) indexRows(c *Controller, rows []store.ConversationProject) {
	for _, row := range rows {
		loc := c.location(row.Host, row.Dir)
		if row.Kind == store.KindService {
			d.rows[row.ID] = row
			if row.ID != schedulerID() && loc.threadID() == row.ID {
				p := d.addAddress(loc)
				p.members = append(p.members, row.ID)
				// An interrupted prompt must not displace the last completed
				// reply when evaluating the owner's reference on recovery.
				if row.ReplySeq > p.latest.ReplySeq {
					p.latest = row
				}
			}
		} else if loc.dir != "" {
			p := d.addAddress(loc)
			d.repositories[row.ID] = p.location.key()
		}
	}
}

func (d *threadDirectory) indexRetained(host string, hb *fleetv1.Heartbeat) {
	for dir, id := range hb.CheckoutIds {
		loc := projectLocation{host, dir}
		if repo := d.retained[loc][id]; id != "" && repo != "" && hb.Checkouts[dir] != "" {
			d.mapWorkspace(loc, localProject(repo))
		}
	}
}

// CheckFolder describes just this selection. Do not change the inventory
// used by subsequent suggestions, even for another path in the same checkout.
func (d *threadDirectory) directoryRoot(at projectLocation, dir *v1.ProjectDirectory) projectLocation {
	if at.host != "" && filepath.IsAbs(dir.Checkout) && filepath.IsAbs(dir.Root) {
		if rel, err := filepath.Rel(dir.Checkout, at.dir); err == nil && filepath.IsLocal(rel) {
			return d.remoteRoot(projectLocation{at.host, dir.Checkout}, dir.Root)
		}
	}
	// No checkout at a freshly admitted remote path supersedes even an
	// ancestor or retained checkout in the last heartbeat.
	if at.host != "" && dir.Checked {
		return at
	}
	return d.root(at)
}

func (d *threadDirectory) remoteRoot(loc projectLocation, root string) projectLocation {
	// Preserve a recorded workspace or retained worktree when the fresh
	// checkout agrees with the report that supplied its identity.
	if bound, ok := d.roots[loc]; ok {
		if reported := d.checkouts[loc.host][loc.dir]; reported == "" || reported == root {
			return bound
		}
	}
	target := projectLocation{loc.host, root}
	// A host cannot claim a controller repository via a common root.
	if bound, ok := d.roots[target]; ok && bound.host == "" {
		return loc
	}
	return target
}

func (d *threadDirectory) indexWorkspaces(c *Controller, r threadRecord) {
	design := r.record.Design
	if len(design.GetAgreements()) == 0 || len(design.Invocations) == 0 {
		return
	}
	repo := design.Agreements[len(design.Agreements)-1].Repository
	if repo == "" {
		return
	}
	loc := localProject(repo)
	for _, inv := range design.Invocations {
		if inv.Workspace != "" {
			d.mapWorkspace(c.location(inv.Host, inv.Workspace), loc)
		}
	}
}

func (d *threadDirectory) mapWorkspace(at, loc projectLocation) {
	if existing, ok := d.roots[at]; ok && existing != loc {
		d.roots[at] = at
		delete(d.aliases, at.threadID())
		return
	}
	d.roots[at] = loc
	// The owner may have opened the reported root between discovery
	// and association, without sending from that address.
	if at.host != "" {
		d.aliases[at.threadID()] = at
	}
}

// ReportCheckouts runs after the node's heartbeat commits. Include materialized
// threads even after the ordinary session moves away. A reader never contacts a node or waits
// for it, including when an agent predates checkout reporting.
func (c *Controller) ReportCheckouts(ctx context.Context, host string, roots map[string]string) ([]string, error) {
	if host == "" || host == c.host {
		return nil, nil
	}
	rows, err := c.db.HostConversationDirs(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("list directories on %s: %w", host, err)
	}
	idx := &c.threadIndex
	idx.Lock()
	if idx.checkouts == nil {
		idx.checkouts = make(map[string]map[string]string)
	}
	previous, reported := idx.checkouts[host]
	discovered := idx.discovered
	idx.checkouts[host] = maps.Clone(roots)
	for _, row := range rows {
		idx.rememberAddress(row.ID, projectLocation{host, row.Dir})
	}
	idx.Unlock()

	changed, before, after := checkoutChange(host, previous, roots)
	var dirs []string
	// A reader can have the persisted report in hand when the first
	// replacement commits, even if the new map is empty. Invalidate the
	// host once, including virtual Shippers on a now absent checkout.
	wakes := initialCheckoutWakes(discovered, host, reported)
	for len(rows) > 0 {
		loc := projectLocation{host, rows[0].Dir}
		dirs = append(dirs, loc.dir)
		refresh := !reported || changed && before.root(loc) != after.root(loc)
		if refresh {
			wakes = append(wakes, after.root(loc).threadID())
			wakes = appendPrior(wakes, discovered, before.root(loc), len(previous) > 0)
		}
		for len(rows) > 0 && rows[0].Dir == loc.dir {
			if refresh {
				wakes = append(wakes, rows[0].ID)
			}
			rows = rows[1:]
		}
	}
	if len(wakes) != 0 && c.ThreadChanges != nil {
		slices.Sort(wakes)
		c.ThreadChanges(0, slices.Compact(wakes))
	}
	return dirs, nil
}

// ServiceSeen marks the materialized histories behind the requested Shipper.
// Going through the same directory as Project also covers a virtual root.
// No alias, empty address or queue is created by this read.
func (c *Controller) ServiceSeen(ctx context.Context, id string) error {
	d, err := c.projectDirectory(ctx, id, false)
	if err != nil {
		return fmt.Errorf("resolve Shipper history: %w", err)
	}
	p := d.shipper(id)
	if p == nil || len(p.members) == 0 {
		return nil
	}
	now := c.now()
	seen := strconv.FormatInt(now.Unix(), 10)
	ops := make([]store.EngineOp, 0, len(p.members))
	for _, member := range p.members {
		ops = append(ops, store.ServiceSeen{ID: member, Seen: seen})
	}
	if err = c.db.ApplyEngine(ctx, ops, now); err != nil {
		return fmt.Errorf("mark Shipper history seen: %w", err)
	}
	return nil
}

func (idx *threadIndex) seedWorkspaces(c *Controller, id string, design *v1.Design) {
	if _, known := idx.workspaces[id]; !known {
		if roots := c.workspaceRoots(design); len(roots) > 0 {
			if idx.workspaces == nil {
				idx.workspaces = make(map[string]map[projectLocation]string)
			}
			idx.workspaces[id] = roots
		}
	}
}

func checkoutChange(host string, previous, roots map[string]string) (bool, threadDirectory, threadDirectory) {
	changed := !maps.Equal(previous, roots)
	var before, after threadDirectory
	if changed {
		before.checkouts = map[string]map[string]string{host: previous}
		after.checkouts = map[string]map[string]string{host: roots}
	}
	return changed, before, after
}

// A virtual reader on the original directory has no session row yet.
func appendPrior(ids []string, discovered map[string]projectLocation, prior projectLocation, reported bool) []string {
	id := prior.threadID()
	if _, visible := discovered[id]; visible || reported {
		return append(ids, id)
	}
	return ids
}

func initialCheckoutWakes(discovered map[string]projectLocation, host string, reported bool) []string {
	if reported {
		return nil
	}
	var ids []string
	for id, loc := range discovered {
		if loc.host == host {
			ids = append(ids, id)
		}
	}
	return ids
}
