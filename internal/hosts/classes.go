package hosts

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Class is one class of machines that orreryd places checks on: the machines named in the class's Hosts, and the
// machines its Launcher launches and retires. Name is the class's name, unique among the classes. Address is what a
// runner is given to reach a machine of the class, with {name} replaced by the machine's name; every class has one.
// Reach lists the hosts that reach the class's machines, by the names the hosts file gives them. Hosts lists the
// machines the file names as members of the class, in file order. Launcher is the host that launches and retires the
// class's machines, and empty when the class launches none, which is what Launched reports. Launch and Retire are the
// argv that launches and retires one machine of the class, and List is the argv that lists the class's machines.
// Limit is how long the class's launch argv may run, the file's limit in seconds; it bounds a launch only, and no run
// placed on the class's machines is limited by it. Most is how many instances of a launched class may be live at once.
type Class struct {
	Name     string        `toml:"name"`
	Address  string        `toml:"address"`
	Reach    []string      `toml:"reach"`
	Hosts    []string      `toml:"hosts"`
	Launcher string        `toml:"launcher"`
	Launch   []string      `toml:"launch"`
	Retire   []string      `toml:"retire"`
	List     []string      `toml:"list"`
	Limit    time.Duration `toml:"limit"`
	Most     int           `toml:"most"`
}

// Launched reports whether the class launches its machines: whether it names a Launcher.
func (c Class) Launched() bool {
	return c.Launcher != ""
}

// ClassesPath returns the classes file's path: classes.toml in the directory of the hosts file that Path names, so
// $XDG_CONFIG_HOME/orrery/classes.toml when XDG_CONFIG_HOME is set, else $HOME/.config/orrery/classes.toml. It fails
// when Path fails.
func ClassesPath(getenv func(string) string) (string, error) {
	path, err := Path(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), "classes.toml"), nil
}

// classKeys are the keys a class table may have. launchKeys are those that only a launched class takes; a fixed class
// that has one of them is refused.
var (
	classKeys  = []string{"name", "address", "reach", "hosts", "launcher", "launch", "retire", "list", "limit", "most"}
	launchKeys = []string{"launch", "retire", "list", "limit", "most"}
)

// maxLimit is the largest limit in seconds that a Duration holds.
const maxLimit = math.MaxInt64 / int64(time.Second)

// classesFile is the classes file as the decoder reads it. Each table of the classes array keeps its keys raw, so that
// each key is read alone and a refusal names the key it is for.
type classesFile struct {
	Classes []map[string]toml.Primitive `toml:"classes"`
}

// LoadClasses reads the classes file that ClassesPath names, and checks each class against known, the hosts file. A
// missing file is no class and no error. Classes are returned in file order. Any other file is refused, with an error
// that names the file, the class and the key, when it does not parse, has a key that no class takes, or breaks a rule.
// The name is lowercase letters, digits and hyphens, and unique among the classes. The address contains {name}. Reach
// is non-empty and names the controller or hosts of known. A class has hosts or a launcher, not both and not neither.
// Hosts are hosts of known. A launcher is the controller or a host of known. A fixed class takes none of launch,
// retire, list, limit or most. A launched class has non-empty launch, retire and list argvs, a limit from 1 second up
// and a most of at least 1.
func LoadClasses(getenv func(string) string, known File) ([]Class, error) {
	path, err := ClassesPath(getenv)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read classes file %s: %w", path, err)
	}
	var file classesFile
	meta, err := toml.Decode(string(data), &file)
	if err != nil {
		return nil, fmt.Errorf("classes file %s: %w", path, err)
	}
	if undecoded := meta.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, key := range undecoded {
			keys = append(keys, key.String())
		}
		return nil, fmt.Errorf("classes file %s: unknown key %s", path, strings.Join(keys, ", "))
	}
	classes := make([]Class, 0, len(file.Classes))
	seen := make(map[string]bool, len(file.Classes))
	for i, keys := range file.Classes {
		class, err := decodeClass(path, meta, keys, i, known)
		if err != nil {
			return nil, err
		}
		if seen[class.Name] {
			return nil, classRefusal(path, strconv.Quote(class.Name), "name", "named twice")
		}
		seen[class.Name] = true
		classes = append(classes, class)
	}
	return classes, nil
}

// classTable is one table of the classes array as it is read: the file's path, the class's label for a refusal, and
// the table's raw keys.
type classTable struct {
	path  string
	class string
	meta  toml.MetaData
	keys  map[string]toml.Primitive
}

// classRefusal is the error that refuses key of class, in the classes file at path.
func classRefusal(path, class, key, format string, args ...any) error {
	return fmt.Errorf("classes file %s: class %s: key %s: %s", path, class, key, fmt.Sprintf(format, args...))
}

// read decodes the value of key in t as a T. A key that is missing, or whose value is not a T, is refused.
func read[T any](t classTable, key string) (T, error) {
	var value T
	raw, ok := t.keys[key]
	if !ok {
		return value, classRefusal(t.path, t.class, key, "missing")
	}
	if err := t.meta.PrimitiveDecode(raw, &value); err != nil {
		return value, classRefusal(t.path, t.class, key, "%v", err)
	}
	return value, nil
}

// argv reads key of t as the argv of a launched class: a list with at least one word.
func argv(t classTable, key string) ([]string, error) {
	words, err := read[[]string](t, key)
	if err != nil {
		return nil, err
	}
	if len(words) == 0 {
		return nil, classRefusal(t.path, t.class, key, "is an empty argv")
	}
	return words, nil
}

// decodeClass reads the table of the class at index, and checks it against known. Its name is read first, so that
// every later refusal names the class; until it is valid, the class is named by its position in the file.
func decodeClass(path string, meta toml.MetaData, keys map[string]toml.Primitive, index int, known File) (Class, error) {
	t := classTable{path: path, class: strconv.Itoa(index + 1), meta: meta, keys: keys}
	name, err := read[string](t, "name")
	if err != nil {
		return Class{}, err
	}
	if !validName(name) {
		return Class{}, classRefusal(path, t.class, "name", "%q is not lowercase letters, digits and hyphens", name)
	}
	t.class = strconv.Quote(name)
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		if !slices.Contains(classKeys, key) {
			return Class{}, classRefusal(path, t.class, key, "unknown key")
		}
	}
	c := Class{Name: name}
	if c.Address, err = read[string](t, "address"); err != nil {
		return Class{}, err
	}
	if !strings.Contains(c.Address, "{name}") {
		return Class{}, classRefusal(path, t.class, "address", "%q does not contain {name}", c.Address)
	}
	if c.Reach, err = read[[]string](t, "reach"); err != nil {
		return Class{}, err
	}
	if len(c.Reach) == 0 {
		return Class{}, classRefusal(path, t.class, "reach", "names no host")
	}
	for _, reach := range c.Reach {
		if !controllerOrHost(known, reach) {
			return Class{}, classRefusal(path, t.class, "reach",
				"unknown host %q: it is neither the controller nor a host of the hosts file", reach)
		}
	}
	_, fixed := keys["hosts"]
	_, launched := keys["launcher"]
	switch {
	case fixed && launched:
		return Class{}, classRefusal(path, t.class, "hosts", "names both hosts and a launcher; a class has one or the other")
	case !fixed && !launched:
		return Class{}, classRefusal(path, t.class, "hosts", "names neither hosts nor a launcher; a class has one or the other")
	case fixed:
		return fixedClass(t, c, known)
	default:
		return launchedClass(t, c, known)
	}
}

// fixedClass completes c, a class with hosts, from its table t.
func fixedClass(t classTable, c Class, known File) (Class, error) {
	for _, key := range launchKeys {
		if _, ok := t.keys[key]; ok {
			return Class{}, classRefusal(t.path, t.class, key, "a fixed class takes no %s", key)
		}
	}
	members, err := read[[]string](t, "hosts")
	if err != nil {
		return Class{}, err
	}
	if len(members) == 0 {
		return Class{}, classRefusal(t.path, t.class, "hosts", "names no host")
	}
	for _, host := range members {
		if !hostNamed(known, host) {
			return Class{}, classRefusal(t.path, t.class, "hosts", "unknown host %q: not a host of the hosts file", host)
		}
	}
	c.Hosts = members
	return c, nil
}

// launchedClass completes c, a class with a launcher, from its table t.
func launchedClass(t classTable, c Class, known File) (Class, error) {
	launcher, err := read[string](t, "launcher")
	if err != nil {
		return Class{}, err
	}
	if !controllerOrHost(known, launcher) {
		return Class{}, classRefusal(t.path, t.class, "launcher",
			"unknown launcher %q: it is neither the controller nor a host of the hosts file", launcher)
	}
	c.Launcher = launcher
	if c.Launch, err = argv(t, "launch"); err != nil {
		return Class{}, err
	}
	if c.Retire, err = argv(t, "retire"); err != nil {
		return Class{}, err
	}
	if c.List, err = argv(t, "list"); err != nil {
		return Class{}, err
	}
	seconds, err := read[int64](t, "limit")
	if err != nil {
		return Class{}, err
	}
	if seconds < 1 || seconds > maxLimit {
		return Class{}, classRefusal(t.path, t.class, "limit", "%d is not from 1 to %d seconds", seconds, maxLimit)
	}
	c.Limit = time.Duration(seconds) * time.Second
	if c.Most, err = read[int](t, "most"); err != nil {
		return Class{}, err
	}
	if c.Most < 1 {
		return Class{}, classRefusal(t.path, t.class, "most", "%d is below 1", c.Most)
	}
	return c, nil
}

// hostNamed reports whether name is the name of a host of the hosts file. The controller is not a host.
func hostNamed(known File, name string) bool {
	return slices.ContainsFunc(known.Hosts, func(host Host) bool { return host.Name == name })
}

// controllerOrHost reports whether name is the controller's name or the name of a host of the hosts file. An empty
// name is neither, even when the hosts file names no controller.
func controllerOrHost(known File, name string) bool {
	return name != "" && (name == known.Name || hostNamed(known, name))
}
