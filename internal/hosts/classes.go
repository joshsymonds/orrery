package hosts

import (
	"errors"
	"path/filepath"
	"time"
)

// Class is one class of machines that orreryd places checks on: the machines named in the class's Hosts, and the
// machines its Launcher launches and retires. Name is the class's name, unique among the classes. Address is the
// address the class's machines are reached at, empty when the class names none. Reach lists the hosts that reach the
// class's machines, by the names the hosts file gives them. Hosts lists the machines the file names as members of the
// class, in file order. Launcher is the host that launches and retires the class's machines, and empty when the class
// launches none, which is what Launched reports. Launch and Retire are the argv that launches and retires one machine
// of the class, and List is the argv that lists the class's machines. Limit is the time limit a run on the class's
// machines is given, zero for none. Most is the most machines of the class that may be up at once.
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

// LoadClasses reads the classes file that ClassesPath names, and checks each class against known, the hosts file. It
// is a stub, not built yet: it returns no classes and an error.
func LoadClasses(_ func(string) string, _ File) ([]Class, error) {
	return nil, errors.New("LoadClasses: not built yet")
}
