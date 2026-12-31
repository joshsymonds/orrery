package main

import (
	"strings"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
)

const localHost = "local"
const scopeLength = 64

type checkout struct {
	Dir          string `json:"dir"`
	RepositoryID string `json:"repositoryId"`
}

type discovery struct {
	OwnerScope string     `json:"ownerScope"`
	Checkouts  []checkout `json:"checkouts"`
}

func defaultDiscovery() discovery {
	return discovery{OwnerScope: strings.Repeat("a", scopeLength), Checkouts: []checkout{
		{Dir: "/work/vada", RepositoryID: "vada"},
		{Dir: "/work/atlas", RepositoryID: "atlas"},
	}}
}

func (d discovery) repository(dir string) string {
	for _, c := range d.Checkouts {
		if c.Dir == dir {
			return c.RepositoryID
		}
	}
	return ""
}

func (d discovery) status(msg *v1.HostStatusRequest) *v1.HostStatusResponse {
	cpu, ram := 24.0, 29.0
	stats := []*v1.HostStat{
		{Label: "CPU", Value: "24%", Percent: &cpu, Level: "ok"},
		{Label: "RAM", Value: "18.6 GB", Percent: &ram, Level: "ok"},
	}
	local := &v1.HostEntry{Name: localHost, Reachable: true}
	if msg.IncludeFolders || msg.IncludeCheckouts {
		for _, c := range d.Checkouts {
			local.Folders = append(local.Folders, c.Dir)
			if msg.IncludeCheckouts {
				local.Checkouts = append(
					local.Checkouts,
					&v1.ResolveProjectResponse{Dir: c.Dir, RepositoryId: c.RepositoryID},
				)
			}
		}
	}
	return &v1.HostStatusResponse{Host: captureHost, Stats: stats, OwnerScope: d.OwnerScope,
		Hosts: []*v1.HostEntry{{Name: captureHost, Reachable: true, Stats: stats}, local}}
}
