package main

import (
	"path/filepath"
	"slices"

	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/store"
)

type receiptGrant struct {
	Worker, Controller, Project, TrustDomain string
	Commands                                 [][]string
}

func verificationDir(getenv func(string) string) (string, error) {
	path, err := store.Path(getenv)
	if err != nil || !filepath.IsAbs(path) {
		return "", errWorkerRecord
	}
	return filepath.Join(filepath.Dir(path), "fleet-proof"), nil
}

func receiptPermission(root string, b fleetinstall.FixedBinding) (receiptGrant, bool) {
	var grant receiptGrant
	if !b.Valid() || readWorkerRecord(root, "receipt-view.json", &grant) != nil || grant.Worker != b.Owner.Principal ||
		grant.Controller != b.Journal.Principal || grant.Project == "" || grant.TrustDomain == "" {
		return receiptGrant{}, false
	}
	return grant, true
}

func (h workerHost) receiptService(state WorkerState, service *hostrelay.WorkerService) {
	service.Receipts = func(binding fleetinstall.FixedBinding) *fleetproof.ReceiptReceiver {
		dir, err := verificationDir(h.getenv)
		if _, ok := receiptPermission(
			state.StateDir,
			binding,
		); !ok || err != nil ||
			filepath.Dir(dir) != filepath.Dir(state.StateDir) {
			return nil
		}
		return &fleetproof.ReceiptReceiver{StateDir: dir}
	}
}

func (h workerHost) authorizeView(root string, b fleetinstall.FixedBinding, work *fleetinstall.SiteWork) error {
	grant, ok := receiptPermission(root, b)
	tool := &work.Local.Tool
	binding := work.Job.Binding
	tool.ReceiptView = ""
	if !ok || binding.Selection.Repository != grant.Project || tool.TrustDomain != grant.TrustDomain ||
		len(binding.Keys) == 0 {
		return nil
	}
	for _, key := range binding.Keys {
		if key.GetKind() != fv.FleetWorkKind_FLEET_WORK_KIND_CAPTURE || key.Repository != grant.Project {
			return nil
		}
	}
	for _, argv := range grant.Commands {
		if len(argv) > 0 && slices.Equal(argv, work.Job.Binding.Argv) {
			dir, err := verificationDir(h.getenv)
			if err != nil || filepath.Dir(dir) != filepath.Dir(root) {
				return errWorkerRecord
			}
			tool.ReceiptView = dir
		}
	}
	return nil
}
