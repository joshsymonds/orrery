package planner

import (
	"context"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// Resolver answers whether a planned task's names resolve for its epic: Gate, whether a gate resolves to a command
// gate; Judge, whether a judge names a defined role; and Writers, the current catalog of eligible profiles.
type Resolver interface {
	Gate(ctx context.Context, epic store.ChangeRow, name string) error
	Judge(ctx context.Context, epic store.ChangeRow, name string) error
	Writers() (roles.File, error)
}

// EnvResolver is the Resolver orreryd uses. It reads its environment through getenv, reads the role file that
// environment names, and reads each epic's project file on the host the epic names in hosts.
type EnvResolver struct {
	getenv func(string) string
	hosts  hostexec.Hosts
}

// NewResolver returns an EnvResolver that reads its environment from environ. hosts resolves each epic's host name to
// the Host its project file is read on; nil means hostexec.LocalHosts.
func NewResolver(environ []string, hosts hostexec.Hosts) EnvResolver {
	if hosts == nil {
		hosts = hostexec.LocalHosts()
	}
	return EnvResolver{getenv: environLookup(environ), hosts: hosts}
}

// Gate returns nil when name resolves to a command gate for epic, from the epic's gates or else the project file the
// epic's base commit holds, read from git on the epic's host. A name that neither defines wraps gates.ErrUnknown. An
// agent gate is refused.
func (r EnvResolver) Gate(ctx context.Context, epic store.ChangeRow, name string) error {
	defined, err := DefineEpicGates(epic.Gates)
	if err != nil {
		return err
	}
	host, err := r.hosts.Host(epic.Host)
	if err != nil {
		return fmt.Errorf("resolve gate: %w", err)
	}
	resolved, err := gates.ResolveAtBase(ctx, host, name, defined, epic.Repository, epic.Base)
	if err != nil {
		return fmt.Errorf("resolve gate: %w", err)
	}
	if resolved.Agent != "" {
		return fmt.Errorf("gate %q is an agent gate, not a command gate", name)
	}
	return nil
}

// Writers reads the local role file afresh for each prompt and return.
func (r EnvResolver) Writers() (roles.File, error) {
	profiles, err := roles.Read(r.getenv)
	if err != nil {
		return roles.File{}, fmt.Errorf("planner writer profiles: %w", err)
	}
	return profiles, nil
}

// Judge resolves name in the local role file. The epic's host must resolve, as Gate requires, but receives no calls.
// A missing role wraps roles.ErrNoRole and lists the defined roles.
func (r EnvResolver) Judge(ctx context.Context, epic store.ChangeRow, name string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("resolve judge: %w", err)
	}
	if _, err := r.hosts.Host(epic.Host); err != nil {
		return fmt.Errorf("resolve judge: %w", err)
	}
	if _, err := roles.Get(r.getenv, name); err != nil {
		return fmt.Errorf("resolve judge: %w", err)
	}
	return nil
}

// DefineEpicGates builds each of an epic's gates with gates.Define. A gate that Define refuses is an error that names it.
func DefineEpicGates(epicGates []store.EpicGate) ([]gates.Gate, error) {
	defined := make([]gates.Gate, 0, len(epicGates))
	for _, epicGate := range epicGates {
		needs := make([]gates.Need, 0, len(epicGate.Needs))
		for _, need := range epicGate.Needs {
			needs = append(needs, gates.Need{Pool: need.Pool, Count: int(need.Count)})
		}
		gate, err := gates.Define(gates.Definition{
			Name:    epicGate.Name,
			Argv:    epicGate.Argv,
			Limit:   epicGate.Limit,
			Needs:   needs,
			Agent:   epicGate.Agent,
			Must:    epicGate.Must,
			MustNot: epicGate.MustNot,
			Always:  epicGate.Always,
			Note:    epicGate.Note,
			Cores:   epicGate.Cores,
			Memory:  epicGate.Memory,
			GPU:     epicGate.GPU,
			VRAM:    epicGate.VRAM,
		})
		if err != nil {
			return nil, fmt.Errorf("define epic gate: %w", err)
		}
		defined = append(defined, gate)
	}
	return defined, nil
}

// environLookup returns a lookup of name in environ. The last entry for name wins, as it does in a process's environment.
func environLookup(environ []string) func(string) string {
	return func(name string) string {
		value := ""
		for _, entry := range environ {
			if key, val, found := strings.Cut(entry, "="); found && key == name {
				value = val
			}
		}
		return value
	}
}
