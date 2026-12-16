package main

import "github.com/joshsymonds/orrery/internal/fleetinstall"

// generation returns a copy whose reads all come from the snapshot that is
// current now. One production step calls it once, so its runtime, records,
// work readers, tools, exchange and fixed registrations come from a single
// generation even if a newer snapshot is published while the step runs. The
// Configure-time wiring (store, intent, factories) is kept as configured.
func (s InstalledServices) generation() InstalledServices {
	if s.current == nil {
		return s
	}
	snapshot := s.current()
	s.current = func() ControllerServices { return snapshot }
	s.Runtime = snapshot.Runtime
	s.Records = snapshot.Records
	s.proofApproval = snapshot.proofApproval
	s.Work.operation = snapshot.Runtime.DeploymentOperation
	s.Work.Origin = snapshot.Work.Origin
	s.Work.Topology = snapshot.Work.Topology
	s.Work.Ceiling = snapshot.Work.Ceiling
	s.Work.Publish = snapshot.Work.Publish
	s.Work.jobs = snapshot.Work.jobs
	return s
}

// tools returns the fixed-builder ports of the newest published snapshot. A
// service without a live handle reads the ports it was configured with.
func (s InstalledServices) tools() map[string]fleetinstall.DeploymentPorts {
	if s.current != nil {
		return s.current().Tools
	}
	return s.deployments
}

// exchange returns the spot export stream of the newest published snapshot.
func (s InstalledServices) exchange() fleetinstall.ExportStream {
	if s.current != nil {
		return s.current().SpotExchange
	}
	return s.spotExchange
}

// premeasure returns the measurement port of the newest published snapshot. A
// service without a live handle has none, so a pending guest stays unmeasured.
func (s InstalledServices) premeasure() *spotPremeasure {
	if s.current == nil {
		return nil
	}
	return s.current().measure
}

// fixed returns the fixed-service registrations of the newest published
// snapshot. Tools are built from the same registrations, so both are read
// from one generation.
func (s InstalledServices) fixed() map[string]FixedService {
	if s.current != nil {
		return s.current().Fixed
	}
	return s.Fixed
}
