package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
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
// gradle in the orrery config directory, $XDG_CONFIG_HOME/orrery, else $HOME/.config/orrery. It returns "" when getenv
// names neither.
func MachineGradleDir(getenv func(string) string) string {
	if config := getenv("XDG_CONFIG_HOME"); config != "" {
		return filepath.Join(config, "orrery", "gradle")
	}
	if home := getenv("HOME"); home != "" {
		return filepath.Join(home, ".config", "orrery", "gradle")
	}
	return ""
}

// GradleFiles is the file system GradleEnviron makes a Gradle home through: a Host's files, a rename that replaces a file
// in one step, so a build that starts while the home is written reads either the old file or the new one, never a
// half-written one, and a symbolic link, which shares the user's own Gradle files. hostexec.Local has it.
type GradleFiles interface {
	hostexec.Files
	Rename(ctx context.Context, from, to string) error
	Symlink(ctx context.Context, target, link string) error
}

// GradleEnviron returns environ with GRADLE_USER_HOME set to the gradle directory under stateDir, for the children a holder
// runs: sessions and steps. That home holds the machine's Gradle settings from machine, the directory
// MachineGradleDir names, so only orreryd's runs see them and no project's own build does:
//   - its gradle.properties is the machine's gradle.properties, when machine holds one, then a blank line, which ends a
//     last machine line that runs on with a backslash, then gradleDaemonOff, which comes last so no machine setting
//     starts a daemon another child's build could reach;
//   - its init.d holds exactly the regular files of the machine's init.d, which Gradle runs before every build, so a
//     script the machine no longer names, such as the build lock script earlier orreryd runs wrote there, is removed.
//
// An empty machine, or one that holds neither, adds nothing, and the home's init.d is then left with no script. The
// machine's settings are optional: one that cannot be read, such as a link to a file that is gone, is logged on logger
// and left out, so the home still turns the daemon off and orreryd still starts. Each file is written under a name of
// its own and renamed into place, since a holder that outlived an earlier orreryd may start a build meanwhile. The home
// links each gradleShared entry of userHome, the user's own Gradle home (UserGradleHome), when that entry exists and
// the home has none yet; an empty userHome links nothing. Every GRADLE_USER_HOME environ held is replaced. The home is
// made, and its files written, removed and linked, through files, and machine is read through it too.
func GradleEnviron(
	ctx context.Context, files GradleFiles, environ []string, stateDir, userHome, machine string, logger *slog.Logger,
) ([]string, error) {
	home := filepath.Join(stateDir, gradleHomeName)
	if err := files.MkdirAll(ctx, home, gradleHomeMode); err != nil {
		return nil, fmt.Errorf("make gradle home: %w", err)
	}
	properties := machineGradleProperties(ctx, files, machine, logger)
	if err := writeReplacing(ctx, files, filepath.Join(home, gradlePropertiesName), properties); err != nil {
		return nil, fmt.Errorf("write gradle properties: %w", err)
	}
	if err := mirrorGradleInit(ctx, files, home, machineGradleInit(ctx, files, machine, logger)); err != nil {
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

// gradleWritingSuffix ends the name a file of the Gradle home is written under before it is renamed into place.
const gradleWritingSuffix = ".orrery-writing"

// writeReplacing writes data to path through files in one step: under path's name with gradleWritingSuffix, then
// renamed over path.
func writeReplacing(ctx context.Context, files GradleFiles, path string, data []byte) error {
	writing := path + gradleWritingSuffix
	if err := files.WriteFile(ctx, writing, data, gradlePropertiesMode); err != nil {
		return fmt.Errorf("write %s: %w", writing, err)
	}
	if err := files.Rename(ctx, writing, path); err != nil {
		return fmt.Errorf("rename %s into place: %w", writing, err)
	}
	return nil
}

// machineGradleProperties returns the home's gradle.properties: the machine's gradle.properties under machine, ended by
// a newline, and a blank line, when it holds one, then gradleDaemonOff. A file that cannot be read is logged and left
// out, and so is a link to a file that is gone.
func machineGradleProperties(ctx context.Context, files GradleFiles, machine string, logger *slog.Logger) []byte {
	if machine == "" {
		return []byte(gradleDaemonOff)
	}
	path := filepath.Join(machine, gradlePropertiesName)
	data, err := files.ReadFile(ctx, path)
	if errors.Is(err, fs.ErrNotExist) {
		if _, lstatErr := files.Lstat(ctx, path); lstatErr == nil {
			logger.WarnContext(ctx, "machine gradle properties are a link to no file; leaving them out", "path", path)
		}
		return []byte(gradleDaemonOff)
	}
	if err != nil {
		logger.WarnContext(
			ctx,
			"machine gradle properties cannot be read; leaving them out",
			"path",
			path,
			"error",
			err,
		)
		return []byte(gradleDaemonOff)
	}
	if len(data) > 0 && !strings.HasSuffix(string(data), "\n") {
		data = append(data, '\n')
	}
	// A blank line ends the machine's last line should it end in a backslash, which Java reads as running on.
	data = append(data, '\n')
	return append(data, gradleDaemonOff...)
}

// mirrorGradleInit makes the home's init.d hold exactly want, each script by name written with its contents, and
// removes every other entry of it. With want empty, the home's init.d holds no script.
func mirrorGradleInit(ctx context.Context, files GradleFiles, home string, want map[string][]byte) error {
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
		if err = writeReplacing(ctx, files, filepath.Join(initDir, name), want[name]); err != nil {
			return fmt.Errorf("write gradle home init script %s: %w", name, err)
		}
	}
	return nil
}

// machineGradleInit returns the contents of each regular file of the machine's init.d under machine, by name: none for
// an empty machine or one with no init.d. A directory or script that cannot be read, such as a link to a file that is
// gone, is logged and left out.
func machineGradleInit(ctx context.Context, files GradleFiles, machine string, logger *slog.Logger) map[string][]byte {
	want := map[string][]byte{}
	if machine == "" {
		return want
	}
	dir := filepath.Join(machine, gradleInitDirName)
	entries, err := files.ReadDir(ctx, dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			logger.WarnContext(ctx, "machine gradle init scripts cannot be listed; leaving them out", "path", dir,
				"error", err)
		}
		return want
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		info, statErr := files.Stat(ctx, path)
		if statErr != nil {
			logger.WarnContext(ctx, "machine gradle init script cannot be read; leaving it out", "path", path,
				"error", statErr)
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		data, readErr := files.ReadFile(ctx, path)
		if readErr != nil {
			logger.WarnContext(ctx, "machine gradle init script cannot be read; leaving it out", "path", path,
				"error", readErr)
			continue
		}
		want[entry.Name()] = data
	}
	return want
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
func linkGradleShared(ctx context.Context, files GradleFiles, home, user string) error {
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
