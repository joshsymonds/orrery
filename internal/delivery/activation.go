package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func (j *job) activate(
	ctx context.Context,
	p *profile,
	env *capture.Environment,
	m *v1.InputManifest,
	tmp string,
) error {
	r := p.Public.Recipe
	if r.Activate == hostTools {
		return nil
	}
	path := filepath.Join(tmp, "activation")
	defer func() {
		if err := os.Remove(path); err != nil {
			return
		}
	}()
	write := []string{"sh", shellFlags, `umask 077; env -0 > "$1"`, "activation", path}
	var argv []string
	switch r.Activate {
	case direnvTools:
		argv = []string{"sh", shellFlags, `umask 077; direnv export json > "$1"`, "activation", path}
	case flakeTools:
		argv = append([]string{"nix", "develop", "--no-update-lock-file", ".#" + r.Shell, "--command"}, write...)
	case devenvTools:
		argv = append([]string{devenvTools, "shell", "--"}, write...)
	default:
		return errors.New("unknown activation")
	}
	got, err := env.Run(ctx, j.Dir, argv)
	if err != nil || got.ExitCode != 0 {
		return fmt.Errorf("resolve %s on the host and verify trust for %s", r.Activate, j.Dir)
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return errors.New("activation returned no environment")
	}
	values := map[string]string{}
	if r.Activate == direnvTools {
		if json.Unmarshal(data, &values) != nil || len(values) == 0 {
			return errors.New("direnv did not export an authorized environment")
		}
	} else {
		for _, entry := range strings.Split(string(data), "\x00") {
			if k, v, ok := strings.Cut(entry, "="); ok {
				values[k] = v
			}
		}
	}
	if failure := p.exports(values, env, m); failure != nil {
		return failure
	}

	return j.rootPaths(ctx, tmp, m)
}

var storeName = regexp.MustCompile(`^[0-9abcdfghijklmnpqrsvwxyz]{32}-[a-zA-Z0-9+._?=-]+$`)

func (p *profile) exports(values map[string]string, env *capture.Environment, m *v1.InputManifest) error {
	for k, v := range values {
		if protected(k) && k != pathName {
			continue
		}
		if _, dup := p.Values[k]; dup {
			return fmt.Errorf("conflicting activated export %s", k)
		}
		env.Values = append(env.Values, k+"="+v)
		if p.Public.Recipe.Activate == direnvTools && k != pathName {
			env.Private = append(env.Private, v)
		}
		for path := range strings.SplitSeq(v, ":") {
			if strings.HasPrefix(path, "/nix/store/") {
				store, _, _ := strings.Cut(strings.TrimPrefix(path, "/nix/store/"), "/")
				if storeName.MatchString(store) {
					m.StorePaths = append(m.StorePaths, "/nix/store/"+store)
				}
			}
		}
	}
	return nil
}

func (j *job) rootPaths(ctx context.Context, tmp string, m *v1.InputManifest) error {
	slices.Sort(m.StorePaths)
	m.StorePaths = slices.Compact(m.StorePaths)
	if len(m.StorePaths) == 0 {
		return nil
	}
	const script = `dir=$1; shift; n=0
for item do
  nix-store -r "$item" --add-root "$dir/root-$n" --indirect
  n=$((n+1))
done`
	argv := append([]string{"sh", shellFlags, script, "root", tmp}, m.StorePaths...)
	result, err := j.hostEnvironment().Run(ctx, j.Dir, argv)
	if err != nil || result.ExitCode != 0 {
		return errors.New("cannot root resolved store paths on this host")
	}
	return nil
}
