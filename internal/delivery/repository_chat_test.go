package delivery

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/delivery/workspace"
	"github.com/joshsymonds/vada/internal/hostexec"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/store"
)

func shipEdit(action, target, words, details string) string {
	return `{"action":"` + action + `","target":"` + target + `","intent":` + stringQuoted(
		words,
	) + `,"details":` + stringQuoted(
		details,
	) + `}`
}

func TestRepositoryOnboarding(t *testing.T) {
	y := newYard(t)
	y.write(projectFile, "[scheduling]\nhosts=['worker']\n")
	y.write(".vada/delivery.md", "Never replace the other service.")
	y.agree()
	status, _ := y.chat("inspect", "How would you ship and schedule here?", "[]", `{"action":"status"}`)
	for _, want := range []string{"worker", y.target("app"), "Scheduler", ".vada/delivery.md", "unconfigured"} {
		if !strings.Contains(status, want) {
			t.Errorf("missing %q in %s", want, status)
		}
	}
	const words = "For future Designs deliver to west, exclude east, verify smoke and restore on failure"
	const details = `{"mandate":true,"destinations":["west"],"exclusions":["east"],"verification":"verify smoke","recovery":"restore on failure"}`
	reply, _ := y.chat("approve", words, "[]", shipEdit("defaults", "", words, details))
	if !strings.Contains(reply, "west") || strings.Contains(reply, "No change") {
		t.Fatal(reply)
	}
	y.Controller = y.restarted()
	retry, _ := y.chat("approve", words, "[]", "")
	if retry != reply {
		t.Fatal(retry)
	}
	linked, clone := y.target("linked"), y.target("clone")
	y.git("worktree", "add", "-q", "--detach", linked, y.base)
	y.git("clone", "-q", y.repo, clone)
	check := func(repo string, approved bool) {
		t.Helper()
		got, _, err := y.shipperTurn(t.Context(), repo, "check-"+identity(repo), "Defaults?", "[]")
		if err != nil || strings.Contains(got, "verify smoke") != approved {
			t.Fatal(repo, got, err)
		}
	}
	y.ShipperChat = chatScript(func(string) string { return `{"action":"status"}` })
	check(linked, true)
	check(clone, false)
	if err := os.Rename(y.repo, y.target("old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(clone, y.repo); err != nil {
		t.Fatal(err)
	}
	check(y.repo, false)
}

func TestRepositoryChatControls(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	words := "Hold list and limit batches to 2"
	edit := shipEdit("shipping", "list", words, `{"hold":true,"limit":2}`)
	reply, _ := y.chat("hold", words, "[]", edit)
	y.chat("hold", words, "[]", "")
	ins := y.state("list").Instructions
	if len(ins) != 1 || !ins[0].Hold || ins[0].GetLimit() != 2 {
		t.Fatal(reply, ins)
	}
	words = "Withdraw all of list/shipchat-hold"
	reply, _ = y.chat("withdraw", words, "[]", shipEdit("shipping", "list", words, `{"withdraw":"list/shipchat-hold"}`))
	ins = y.state("list").Instructions
	if len(ins) != 2 || ins[1].Withdraw != ins[0].Id {
		t.Fatal(reply, ins)
	}
	words = "Revoke list/list-candidate at " + y.target("app")
	reply, _ = y.chat(
		"revoke",
		words,
		"[]",
		shipEdit(
			"grant",
			"list",
			words,
			`{"candidate":"list-candidate","revoke":true,"destinations":[`+stringQuoted(y.target("app"))+`]}`,
		),
	)
	if len(y.state("list").Grants) != 1 || !y.state("list").Grants[0].Grant.Revoke {
		t.Fatal(reply)
	}
}

func TestRepositoryTiming(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	words := "Hold all delivery for this project, batches of 2"
	reply, _ := y.chat("hold", words, "[]", shipEdit("defaults", "", words, `{"hold":true,"limit":2}`))
	s := y.state("list")
	k := s.candidate("list-candidate")
	_, err := y.permit(t.Context(), s, s.release("list-candidate"), k, y.target("app"), false)
	if err == nil || !strings.Contains(err.Error(), "project") {
		t.Fatal(reply, err)
	}
	words = "Release the project hold"
	y.chat("release", words, "[]", shipEdit("defaults", "", words, `{"hold":false}`))
	_, err = y.permit(t.Context(), s, s.release("list-candidate"), k, y.target("app"), false)
	if err != nil {
		t.Fatal(err)
	}
}

func TestRepositoryExactQueue(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	original := y.repo
	linked := y.target("linked")
	y.git("worktree", "add", "-q", "--detach", linked, y.base)
	y.repo = linked
	y.design("notes", y.base, nil)
	d, err := y.directory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p := d.shipper(localProject(original).threadID())
	if !p.conflicting {
		t.Fatal("two queues silently merged")
	}
	for _, words := range []string{"hold", "queue-" + identity(original) + " and queue-" + identity(linked), "queue-" + identity(linked) + "-other"} {
		if got := p.selectedQueue(words); got != "" {
			t.Fatal("ambiguous", words, got)
		}
	}
	if got := p.selectedQueue("hold notes in queue-" + identity(linked)); got != linked {
		t.Fatal(got)
	}
	if !strings.Contains(p.queueChoices(), original) || !strings.Contains(p.queueChoices(), linked) {
		t.Fatal(p.queueChoices())
	}
}

func TestRepositoryFirstRetained(t *testing.T) {
	y := newYard(t)
	y.write(projectFile, projectTOML)
	y.agree()
	ctx := t.Context()
	if err := y.db.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineAdd{ID: "talk", Host: y.host, Dir: y.repo, Kind: store.KindEngine}},
		y.now(),
	); err != nil {
		t.Fatal(err)
	}
	const words = "Deliver future Designs to west and keep east excluded"
	reply, _ := y.chat(
		"defaults",
		words,
		"[]",
		shipEdit("defaults", "", words, `{"mandate":true,"destinations":["west"],"exclusions":["east"]}`),
	)
	s := y.state("new")
	a := &v1.AgreeRequest{Base: y.base}
	if err := y.selectCheckout(ctx, s, "talk", a); err != nil {
		t.Fatal(err)
	}
	p, err := y.submissionDefaults(ctx, a.Repository, s.Checkout)
	if err != nil || !p.Mandate || !slices.Equal(p.Exclusions, []string{"east"}) {
		t.Fatal(reply, p, err)
	}
	words2 := "Revoke project delivery"
	y.chat("revoke", words2, "[]", shipEdit("defaults", "", words2, `{"revoked":true}`))
	y.chat("defaults", words, "[]", "")
	p, err = y.restarted().submissionDefaults(ctx, a.Repository, s.Checkout)
	if err != nil || p.Mandate || !p.Revoked || !slices.Equal(p.Exclusions, []string{"east"}) {
		t.Fatal(p, err)
	}
}

func TestRepositoryStaleTurn(t *testing.T) {
	y := newYard(t)
	y.agree()
	ctx := t.Context()
	const words = "Deliver to west by default"
	const update = `{"mandate":true,"destinations":["west"]}`
	for _, bad := range []string{"They said " + words, words + "?", "“" + words + "”", "Deliver to east by default"} {
		reply, _ := y.chat(identity(bad), bad, "[]", shipEdit("defaults", "", bad, update))
		if !strings.Contains(reply, "No change") {
			t.Fatal(reply)
		}
	}
	y.ShipperChat = chatScript(func(string) string {
		const latest = "Revoke all project delivery"
		y.chat("later", latest, "[]", shipEdit("defaults", "", latest, `{"revoked":true}`))
		return shipEdit("defaults", "", words, update)
	})
	reply, _, err := y.shipperTurn(ctx, y.repo, "earlier", words, "[]")
	if err != nil || !strings.Contains(reply, "No change") {
		t.Fatal(reply, err)
	}
	p, err := y.repositoryDefaults(ctx, y.repo)
	if err != nil || !p.Revoked || p.Mandate {
		t.Fatal(p, err)
	}
}

func TestRepositoryRemoteDefaults(t *testing.T) {
	y := newYard(t)
	y.write(projectFile, projectTOML)
	y.agree()
	node := &checkoutProbe{Host: hostexec.NewLocal(), root: t.TempDir()}
	y.steps = placementSteps(hostexec.Map{"desk": node})
	loc := projectLocation{host: "desk", dir: y.repo}
	const words = "Deliver future Designs to west"
	y.ShipperChat = chatScript(func(input string) string {
		if !strings.Contains(input, "builder") || !strings.Contains(input, y.target("app")) {
			t.Fatal(input)
		}
		return shipEdit("defaults", "", words, `{"mandate":true,"destinations":["west"]}`)
	})
	reply, _, err := y.remoteRepositoryTurn(t.Context(), loc, "remote", words, "[]")
	if err != nil || !strings.Contains(reply, "west") {
		t.Fatal(reply, err)
	}
	local, err := y.repositoryDefaults(t.Context(), y.repo)
	if err != nil || local.Mandate {
		t.Fatal(local, err)
	}
}

func TestRepositoryMixedOwnerTurn(t *testing.T) {
	y := newYard(t)
	y.agree()
	ctx := t.Context()
	if err := y.db.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineAdd{ID: "session", Host: y.host, Dir: y.repo}},
		y.now(),
	); err != nil {
		t.Fatal(err)
	}
	const words = "Prefer builder for this project and deliver to west by default"
	if err := y.ledger.SetHost(ctx, schedulerBuilder()); err != nil {
		t.Fatal(err)
	}
	y.Scheduler = scriptedScheduling(projectAnswer(preferProject, "", words))
	y.ShipperChat = chatScript(func(string) string {
		return strings.TrimSuffix(
			shipEdit("defaults", "", words, `{"destinations":["west"],"mandate":true}`),
			"}",
		) + `,"scheduling":true}`
	})
	web, phone, _ := threadClients(t, y, true)
	id := oneProject(t, web, localProject(y.repo), 1)
	watch := phone.open(t, id)
	nextThread(t, watch)
	if err := web.say(ctx, id, "both", words, 1); err != nil {
		t.Fatal(err)
	}
	var reply string
	for reply == "" {
		for _, item := range nextThread(t, watch).Items {
			if item.Kind == "reply" {
				reply = item.Text
			}
		}
	}
	if !strings.Contains(reply, "Preferred by owner") || !strings.Contains(reply, "west") {
		t.Fatal(reply)
	}
	key := digestID(id, web.device, "both")
	row, ok, err := y.db.Delivery(ctx, "shipchat/"+key)
	var pinned shipDecision
	if err != nil || !ok || json.Unmarshal(row.Data, &pinned) != nil || pinned.Plan == nil || !pinned.Plan.Schedule ||
		pinned.Words != words ||
		pinned.Plan.Project != gitProject(y.host, sourceID(workspace.ProjectCommonDir(y.repo))) {
		t.Fatal("missing mixed decision", pinned, err)
	}
	// Replay after a lost acknowledgement with neither interpreter installed.
	before := schedulerSnapshot(t, y.Controller).Hosts
	c := y.restarted()
	if _, _, err = c.applyShipDecision(ctx, row, pinned.Repository, key, words); err != nil {
		t.Fatal(err)
	}
	project := pinned.Plan.Project
	record, err := c.readRepository(ctx, project)
	hosts := schedulerSnapshot(t, c).Hosts
	if err != nil || record.Version != 1 || !record.Policy.Mandate ||
		!slices.Equal(record.Policy.Destinations, []string{"west"}) ||
		len(hosts) != 1 || !slices.Equal(hosts[0].Owner.Preferred, []string{project}) ||
		len(before) != 1 || hosts[0].Owner.Revision != before[0].Owner.Revision {
		t.Fatal("expected one decision in each service for the same project", record, hosts, err)
	}
}

func TestRepositoryRollback(t *testing.T) {
	y := newYard(t)
	y.install("app", oldList)
	y.part("app", "rollback")["approvals"] = []string{"grant"}
	y.singleton(brokenList, "app")
	y.publish("list")
	words := "Roll back list/list-candidate at " + y.target("app")
	reply, _ := y.chat(
		"back",
		words,
		"[]",
		shipEdit(
			"rollout",
			"list",
			words,
			`{"candidate":"list-candidate","rollback":[`+stringQuoted(y.target("app"))+`]}`,
		),
	)
	if !strings.Contains(reply, "Recorded") {
		t.Fatal(reply)
	}
	y.settle()
	y.holds("app", oldList)
}

func TestRepositoryOwnerInstructions(t *testing.T) {
	y := newYard(t)
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"notes": "update"}), intended(publicationRequired))
	for _, edit := range []struct{ id, action, words, details string }{
		{"destination", "audience", "For list require west and exclude east", `{"members":[{"target":"west","state":"AUDIENCE_STATE_REQUIRED"},{"target":"east","state":"AUDIENCE_STATE_EXCLUDED"}]}`},
		{"deliver", "shipping", "Delegate delivery of list", `{"mandate":true}`},
		{"timing", "shipping", "Release list from 09:00 to 17:00 UTC and wait 20 seconds", `{"windows":[{"start":"09:00","end":"17:00","zone":"UTC"}],"waitSeconds":20}`},
		{"ack", "shipping", "Approve smoke for list", `{"approve":["smoke"]}`},
		{"binding", "shipping", "For list bind inspect to git status", `{"binding":{"id":"inspect","command":["git","status"]}}`},
	} {
		reply, _ := y.chat(edit.id, edit.words, "[]", shipEdit(edit.action, "list", edit.words, edit.details))
		if !strings.Contains(reply, "Recorded") {
			t.Fatal(reply)
		}
	}
	s := y.state("list")
	if len(s.Audience) != 1 || s.Audience[0].Actor != owner || !s.delegated() || len(s.Instructions) != 4 ||
		len(s.Instructions[1].Windows) != 1 ||
		!slices.Equal(s.Instructions[2].Approve, []string{"smoke"}) ||
		s.Instructions[3].Binding.GetId() != "inspect" {
		t.Fatal(s.Audience, s.Instructions)
	}
	for _, words := range []string{"For list bind inspect to ls", "For other bind inspect to git status"} {
		reply, _ := y.chat(
			identity(words),
			words,
			"[]",
			shipEdit("shipping", "list", words, `{"binding":{"id":"inspect","command":["git","status"]}}`),
		)
		if !strings.Contains(reply, "No change") || y.state("list").version != s.version {
			t.Fatal(reply)
		}
	}
}

func TestRepositoryDissolveBatch(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	id := y.lane().Batches[0].Id
	words := "For list dissolve " + id
	reply, _ := y.chat(
		"dissolve",
		words,
		"[]",
		shipEdit("shipping", "list", words, `{"dissolve":`+stringQuoted(id)+`}`),
	)
	if !strings.Contains(reply, "Recorded") {
		t.Fatal(reply)
	}
	y.settle()
	if b := y.lane().batch(id); b == nil || b.State != batchDissolved {
		t.Fatal(b)
	}
}

func TestRepositoryLiftOnlyHold(t *testing.T) {
	y := newYard(t)
	y.singleton(shippedList, "app")
	y.tell(
		"list",
		"pause",
		&v1.ShippingInstruction{
			Hold:        true,
			WaitSeconds: new(int64(40)),
			Limit:       new(int64(2)),
			Text:        "hold and keep batching",
		},
	)
	y.tell("list", "other", &v1.ShippingInstruction{Hold: true, Text: "unrelated"})
	const words = "Lift just the hold on list/pause"
	reply, _ := y.chat("unpause", words, "[]", shipEdit("lift", "list/pause", words, ""))
	ins := y.state("list").Instructions
	if len(ins) != 3 || ins[2].Hold || ins[2].Withdraw != "list/pause" || ins[2].GetWaitSeconds() != 40 ||
		ins[2].GetLimit() != 2 ||
		!slices.Contains(inEffect(ins), "list/other") {
		t.Fatal(reply, ins)
	}
}
