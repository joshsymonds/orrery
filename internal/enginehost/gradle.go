package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// gradleHomeName is the directory under the state directory that GradleEnviron makes the GRADLE_USER_HOME of every child
// a holder runs.
const gradleHomeName = "gradle"

// gradleHomeVar names Gradle's user home in the environment.
const gradleHomeVar = "GRADLE_USER_HOME"

// gradleDaemonOff turns off the Gradle daemon. A daemon serves every later build of the user that can reach it, so a
// build in one step could run in a daemon another step started, and a holder's scope is stopped when the holder ends
// (holder.Keeper), which would end that daemon under the other step's build. Gradle reads the home's gradle.properties
// ahead of a project's own, so the engine sets only what every child's build needs whatever its project. The
// environment's GRADLE_OPTS is no place for it: a project's dev shell can replace it.
const gradleDaemonOff = "org.gradle.daemon=false\n"

// gradleHomeMode is the mode of the Gradle home GradleEnviron makes: this user's only.
const gradleHomeMode = 0o700

// gradlePropertiesMode is the mode of the gradle.properties and the init scripts GradleEnviron writes.
const gradlePropertiesMode = 0o600

// The machine's Gradle settings for orreryd's runs, under its Gradle directory (MachineGradleDir): the properties every
// build of a child reads, and the init scripts Gradle runs before every such build.
const (
	gradlePropertiesName = "gradle.properties"
	gradleInitDirName    = "init.d"
)

// gradleShared returns the entries of the user's own Gradle home that GradleEnviron's home links to, so builds share the
// dependency caches, native libraries, wrapper distributions and Android files the user already has. Gradle locks the
// caches for use by many builds at once.
func gradleShared() []string {
	return []string{"caches", "native", "wrapper", "android"}
}

// MachineGradleDir returns the directory of the machine's Gradle settings for orreryd's runs, as getenv names it:
// gradle in the orrery config directory, $XDG_CONFIG_HOME/orrery, else $HOME/.config/orrery, beside the machine's pool
// file. It returns "" when getenv names neither.
func MachineGradleDir(getenv func(string) string) string {
	if config := getenv("XDG_CONFIG_HOME"); config != "" {
		return filepath.Join(config, "orrery", "gradle")
	}
	if home := getenv("HOME"); home != "" {
		return filepath.Join(home, ".config", "orrery", "gradle")
	}
	return ""
}

// GradleEnviron returns environ with GRADLE_USER_HOME set to the gradle directory under stateDir, for the children a holder
// runs: sessions, steps and gates. That home holds the machine's Gradle settings from machine, the directory
// MachineGradleDir names, so only orreryd's runs see them and no project's own build does:
//   - its gradle.properties is the machine's gradle.properties, when machine holds one, then gradleDaemonOff, which comes
//     last so no machine setting starts a daemon another child's build could reach;
//   - its init.d holds exactly the regular files of the machine's init.d, which Gradle runs before every build, so a
//     script the machine no longer names, such as the build lock script earlier orreryd runs wrote there, is removed.
//
// An empty machine, or one that holds neither, adds nothing. The home links each gradleShared entry of userHome, the
// user's own Gradle home (UserGradleHome), when that entry exists and the home has none yet; an empty userHome links
// nothing. Every GRADLE_USER_HOME environ held is replaced. The home is made, and its files written, removed and
// linked, through files, the file system of the Host the home is made on, and machine is read through it too.
func GradleEnviron(
	ctx context.Context, files hostexec.Files, environ []string, stateDir, userHome, machine string,
) ([]string, error) {
	home := filepath.Join(stateDir, gradleHomeName)
	if err := files.MkdirAll(ctx, home, gradleHomeMode); err != nil {
		return nil, fmt.Errorf("make gradle home: %w", err)
	}
	if err := writeGradleProperties(ctx, files, home, machine); err != nil {
		return nil, err
	}
	if err := mirrorGradleInit(ctx, files, home, machine); err != nil {
		return nil, err
	}
	if userHome != "" {
		if err := linkGradleShared(ctx, files, home, userHome); err != nil {
			return nil, err
		}
	}
	out := make([]string, 0, len(environ)+1)
	for _, entry := range environ {
		if !strings.HasPrefix(entry, gradleHomeVar+"=") {
			out = append(out, entry)
		}
	}
	return append(out, gradleHomeVar+"="+home), nil
}

// writeGradleProperties writes the home's gradle.properties as machineGradleProperties gives it.
func writeGradleProperties(ctx context.Context, files hostexec.Files, home, machine string) error {
	properties, err := machineGradleProperties(ctx, files, machine)
	if err != nil {
		return err
	}
	if err = files.WriteFile(ctx, filepath.Join(home, gradlePropertiesName), properties,
		gradlePropertiesMode); err != nil {
		return fmt.Errorf("write gradle properties: %w", err)
	}
	return nil
}

// machineGradleProperties returns the home's gradle.properties: the machine's gradle.properties under machine, ended by
// a newline, when it holds one, then gradleDaemonOff.
func machineGradleProperties(ctx context.Context, files hostexec.Files, machine string) ([]byte, error) {
	if machine == "" {
		return []byte(gradleDaemonOff), nil
	}
	path := filepath.Join(machine, gradlePropertiesName)
	data, err := files.ReadFile(ctx, path)
	if errors.Is(err, fs.ErrNotExist) {
		return []byte(gradleDaemonOff), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read machine gradle properties %s: %w", path, err)
	}
	if len(data) > 0 && !strings.HasSuffix(string(data), "\n") {
		data = append(data, '\n')
	}
	return append(data, gradleDaemonOff...), nil
}

// mirrorGradleInit makes the home's init.d hold exactly the regular files of the machine's init.d under machine, each
// written with its contents, and removes every other entry of it. A machine with no init.d leaves the home's init.d
// empty.
func mirrorGradleInit(ctx context.Context, files hostexec.Files, home, machine string) error {
	want, err := machineGradleInit(ctx, files, machine)
	if err != nil {
		return err
	}
	initDir := filepath.Join(home, gradleInitDirName)
	held, err := files.ReadDir(ctx, initDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("list gradle home init scripts: %w", err)
	}
	for _, entry := range held {
		if _, keep := want[entry.Name()]; keep {
			continue
		}
		if err = files.RemoveAll(ctx, filepath.Join(initDir, entry.Name())); err != nil {
			return fmt.Errorf("remove gradle home init script %s: %w", entry.Name(), err)
		}
	}
	if len(want) == 0 {
		return nil
	}
	if err = files.MkdirAll(ctx, initDir, gradleHomeMode); err != nil {
		return fmt.Errorf("make gradle home init dir: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if err = files.WriteFile(ctx, filepath.Join(initDir, name), want[name], gradlePropertiesMode); err != nil {
			return fmt.Errorf("write gradle home init script %s: %w", name, err)
		}
	}
	return nil
}

// machineGradleInit returns the contents of each regular file of the machine's init.d under machine, by name: none for
// an empty machine or one with no init.d.
func machineGradleInit(ctx context.Context, files hostexec.Files, machine string) (map[string][]byte, error) {
	want := map[string][]byte{}
	if machine == "" {
		return want, nil
	}
	dir := filepath.Join(machine, gradleInitDirName)
	entries, err := files.ReadDir(ctx, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return want, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list machine gradle init scripts %s: %w", dir, err)
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		info, statErr := files.Stat(ctx, path)
		if statErr != nil {
			return nil, fmt.Errorf("inspect machine gradle init script %s: %w", entry.Name(), statErr)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		data, readErr := files.ReadFile(ctx, path)
		if readErr != nil {
			return nil, fmt.Errorf("read machine gradle init script %s: %w", entry.Name(), readErr)
		}
		want[entry.Name()] = data
	}
	return want, nil
}

// UserGradleHome returns the user's own Gradle home as getenv names it: GRADLE_USER_HOME, else HOME/.gradle, else ""
// when it names neither.
func UserGradleHome(getenv func(string) string) string {
	if home := getenv(gradleHomeVar); home != "" {
		return home
	}
	if home := getenv("HOME"); home != "" {
		return filepath.Join(home, ".gradle")
	}
	return ""
}

// linkGradleShared links each gradleShared entry of user into home, when user has it and home has no entry by that name.
// It inspects and links through files.
func linkGradleShared(ctx context.Context, files hostexec.Files, home, user string) error {
	for _, name := range gradleShared() {
		target := filepath.Join(user, name)
		if _, err := files.Stat(ctx, target); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return fmt.Errorf("inspect gradle %s: %w", name, err)
		}
		link := filepath.Join(home, name)
		if _, err := files.Lstat(ctx, link); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("inspect gradle home %s: %w", name, err)
		}
		if err := files.Symlink(ctx, target, link); err != nil {
			return fmt.Errorf("link gradle %s: %w", name, err)
		}
	}
	return nil
}
