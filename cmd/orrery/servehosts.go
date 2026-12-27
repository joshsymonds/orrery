package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/server"
)

// setServeHosts sets the controller's orrery name and the orrery name of each host of the hosts file, in file order, on
// cfg. The name is the file's top-level name when it sets one, and the machine's host name otherwise, as orreryd names
// the controller. Without a hosts file the name is the host name and no host is set, so serve is as it was before
// hosts.toml existed. A hosts file that lists a host with no usable fleet secret is an error, as fleetSecretOf gives
// it: serve still reads the fleet secret file.
func setServeHosts(cfg *server.Config, getenv func(string) string, fleetSecretFile string) error {
	var file hosts.File
	if _, pathErr := hosts.Path(getenv); pathErr == nil {
		loaded, err := hosts.Load(getenv)
		if err != nil {
			return fmt.Errorf("serve: load hosts: %w", err)
		}
		file = loaded
	}
	if _, err := fleetSecretOf(file, fleetSecretFile); err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	name := file.Name
	if name == "" {
		host, err := os.Hostname()
		if err != nil {
			return fmt.Errorf("serve: host name: %w", err)
		}
		name = host
	}
	names := make([]string, 0, len(file.Hosts))
	for _, host := range file.Hosts {
		names = append(names, host.Name)
	}
	cfg.HostName, cfg.Hosts, cfg.DefaultHost = name, names, file.Default
	return nil
}

// fleetSecretOf returns the fleet secret that the file at path holds, which serve reads.
// A file that lists no host needs none, so it returns "" and no error. A file that lists a host needs one: an unset
// path, or a file that node.ReadSecret refuses, is an error that names --fleet-secret.
func fleetSecretOf(file hosts.File, path string) (string, error) {
	if len(file.Hosts) == 0 {
		return "", nil
	}
	if path == "" {
		return "", errors.New("--fleet-secret: needed, since hosts.toml lists a host, the file of the fleet secret")
	}
	secret, err := node.ReadSecret(path)
	if err != nil {
		return "", fmt.Errorf("--fleet-secret: %w", err)
	}
	return secret, nil
}
