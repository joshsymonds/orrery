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

// maxLimit is the largest limit in seconds that a Duration holds.
const maxLimit = math.MaxInt64 / int64(time.Second)

// classKey reports whether key is one a class table may have.
func classKey(key string) bool {
	switch key {
	case "name", "address", "reach", "hosts", "launcher", "launch", "retire", "list", "limit", "most":
		return true
	}
	return false
}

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
	var class Class
	for i, keys := range file.Classes {
		class, err = decodeClass(path, meta, keys, i, known)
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

// classTable is one table of the classes array as it is read: the file's path, the class's label for a refusal, the
// decoder that reads the table's values, and the table's raw keys.
type classTable struct {
	path  string
	class string
	meta  toml.MetaData
	keys  map[string]toml.Primitive
}

// refuse is the error that refuses key of the table's class.
func (table classTable) refuse(key, format string, args ...any) error {
	return classRefusal(table.path, table.class, key, format, args...)
}

// classRefusal is the error that refuses key of class, in the classes file at path.
func classRefusal(path, class, key, format string, args ...any) error {
	return fmt.Errorf("classes file %s: class %s: key %s: %s", path, class, key, fmt.Sprintf(format, args...))
}

// read decodes the value of key in table as a T. A key that is missing, or whose value is not a T, is refused.
func read[T any](table classTable, key string) (T, error) {
	var value T
	raw, ok := table.keys[key]
	if !ok {
		return value, table.refuse(key, "missing")
	}
	if err := table.meta.PrimitiveDecode(raw, &value); err != nil {
		return value, table.refuse(key, "%v", err)
	}
	return value, nil
}

// argv reads key of table as the argv of a launched class: a list with at least one word.
func argv(table classTable, key string) ([]string, error) {
	words, err := read[[]string](table, key)
	if err != nil {
		return nil, err
	}
	if len(words) == 0 {
		return nil, table.refuse(key, "is an empty argv")
	}
	return words, nil
}

// decodeClass reads the table of the class at index, and checks it against known. Its name is read first, so that
// every later refusal names the class; until it is valid, the class is named by its position in the file.
func decodeClass(
	path string, meta toml.MetaData, keys map[string]toml.Primitive, index int, known File,
) (Class, error) {
	table := classTable{path: path, class: strconv.Itoa(index + 1), meta: meta, keys: keys}
	name, err := read[string](table, "name")
	if err != nil {
		return Class{}, err
	}
	if !validName(name) {
		return Class{}, table.refuse("name", "%q is not lowercase letters, digits and hyphens", name)
	}
	table.class = strconv.Quote(name)
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		if !classKey(key) {
			return Class{}, table.refuse(key, "unknown key")
		}
	}
	class, err := sharedKeys(table, name, known)
	if err != nil {
		return Class{}, err
	}
	_, fixed := keys["hosts"]
	_, launched := keys["launcher"]
	switch {
	case fixed && launched:
		return Class{}, table.refuse("hosts",
			"names both hosts and a launcher; a class has one or the other")
	case !fixed && !launched:
		return Class{}, table.refuse("hosts",
			"names neither hosts nor a launcher; a class has one or the other")
	case fixed:
		return fixedClass(table, class, known)
	default:
		return launchedClass(table, class, known)
	}
}

// sharedKeys reads the keys every class has, address and reach, into a class named name.
func sharedKeys(table classTable, name string, known File) (Class, error) {
	class := Class{Name: name}
	var err error
	if class.Address, err = read[string](table, "address"); err != nil {
		return Class{}, err
	}
	if !strings.Contains(class.Address, "{name}") {
		return Class{}, table.refuse("address", "%q does not contain {name}", class.Address)
	}
	if class.Reach, err = read[[]string](table, "reach"); err != nil {
		return Class{}, err
	}
	if len(class.Reach) == 0 {
		return Class{}, table.refuse("reach", "names no host")
	}
	for _, reach := range class.Reach {
		if !controllerOrHost(known, reach) {
			return Class{}, table.refuse("reach",
				"unknown host %q: it is neither the controller nor a host of the hosts file", reach)
		}
	}
	return class, nil
}

// fixedClass completes class, a class with hosts, from its table.
func fixedClass(table classTable, class Class, known File) (Class, error) {
	for _, key := range []string{"launch", "retire", "list", "limit", "most"} {
		if _, ok := table.keys[key]; ok {
			return Class{}, table.refuse(key, "a fixed class takes no %s", key)
		}
	}
	members, err := read[[]string](table, "hosts")
	if err != nil {
		return Class{}, err
	}
	if len(members) == 0 {
		return Class{}, table.refuse("hosts", "names no host")
	}
	for _, host := range members {
		if !hostNamed(known, host) {
			return Class{}, table.refuse("hosts",
				"unknown host %q: not a host of the hosts file", host)
		}
	}
	class.Hosts = members
	return class, nil
}

// launchedClass completes class, a class with a launcher, from its table.
func launchedClass(table classTable, class Class, known File) (Class, error) {
	launcher, err := read[string](table, "launcher")
	if err != nil {
		return Class{}, err
	}
	if !controllerOrHost(known, launcher) {
		return Class{}, table.refuse("launcher",
			"unknown launcher %q: it is neither the controller nor a host of the hosts file", launcher)
	}
	class.Launcher = launcher
	if class.Launch, err = argv(table, "launch"); err != nil {
		return Class{}, err
	}
	if class.Retire, err = argv(table, "retire"); err != nil {
		return Class{}, err
	}
	if class.List, err = argv(table, "list"); err != nil {
		return Class{}, err
	}
	seconds, err := read[int64](table, "limit")
	if err != nil {
		return Class{}, err
	}
	if seconds < 1 || seconds > maxLimit {
		return Class{}, table.refuse("limit", "%d is not from 1 to %d seconds", seconds, maxLimit)
	}
	class.Limit = time.Duration(seconds) * time.Second
	if class.Most, err = read[int](table, "most"); err != nil {
		return Class{}, err
	}
	if class.Most < 1 {
		return Class{}, table.refuse("most", "%d is below 1", class.Most)
	}
	return class, nil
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
