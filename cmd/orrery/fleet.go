package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/store"
)

func fleetCommand(ctx context.Context, args []string, out io.Writer, getenv func(string) string) error {
	if len(args) == 2 && args[0] == "launcher-pin" {
		if err := fleetinstall.ServeLauncherPin(getenv, args[1], out); err != nil {
			return fmt.Errorf("launcher pin: %w", err)
		}
		return nil
	}
	if len(args) == 2 && args[0] == "launcher-premeasure-pin" {
		if err := fleetinstall.ServeLauncherPremeasurePin(getenv, args[1], out); err != nil {
			return fmt.Errorf("launcher premeasure pin: %w", err)
		}
		return nil
	}
	if len(args) > 0 && args[0] == "verify" {
		return verifyFleet(ctx, args[1:], out, getenv)
	}
	if len(args) == 0 || args[0] != "validate" {
		return usagef("fleet: expected validate --explain FILE, exercise or verify")
	}
	return validateFleet(ctx, args[1:], out, getenv)
}

func validateFleet(ctx context.Context, args []string, out io.Writer, getenv func(string) string) error {
	in, err := fleetInspection(args)
	if err != nil {
		return err
	}
	reader := fleetinventory.Reader{Getenv: getenv}
	if path, pathErr := store.Path(getenv); pathErr == nil {
		reader.Store = store.NewReader(path)
	}
	in.Inventory, err = reader.ReadInventory(ctx, in.Inventory.Facts)
	if err != nil {
		return fmt.Errorf("fleet inventory: %w", err)
	}
	result, err := (fleet.Offline{}).Validate(ctx, in)
	if err != nil {
		return fmt.Errorf("fleet validation refused (no fallback): %w", err)
	}
	var text strings.Builder
	fmt.Fprintf(
		&text,
		"Valid pre-activation declaration v%d; fleet execution inactive; live eligibility unavailable, never authorized.\n",
		fleet.Version,
	)
	fmt.Fprintln(&text, "Old readers without fleet features cannot execute required profiles; no local fallback.")
	for _, finding := range result.Peer.Findings {
		fmt.Fprintln(&text, finding.Summary)
	}
	fmt.Fprintln(
		&text,
		"Authenticated identity, catalog, runner, capability and policy pins unavailable; no admission or spending authority.",
	)
	fmt.Fprintf(
		&text,
		"Private snapshot: classes=%d pools=%d store unavailable=%t; historical readings are not authority.\n",
		len(in.Inventory.Classes),
		len(in.Inventory.Pools),
		in.Inventory.StoreUnavailable,
	)
	if in.Inventory.StoreUnavailable {
		fmt.Fprintln(&text, "Controller: recorded observations unavailable; fleet size unknown.")
	}
	if in.Inventory.Classes == nil || in.Inventory.Facts.Origin.Host == "" {
		fmt.Fprintln(
			&text,
			"Class reach unavailable without private classes and a specified origin; endpoint and device trust unavailable.",
		)
	}
	if result.Draft {
		fmt.Fprintln(&text, "Explicit draft: no installed source selected; code and observed lock unpinned.")
	} else {
		fmt.Fprintf(&text, "Pinned source %s; no checkout edits applied.\n", result.Source)
	}
	fmt.Fprintf(&text, "declaration sha256=%s; changed pins require revalidation\n", result.SHA256)
	for _, profile := range result.Profiles {
		explainProfile(&text, profile)
	}
	if _, err = io.WriteString(out, text.String()); err != nil {
		return fmt.Errorf("write fleet explanation: %w", err)
	}
	return nil
}

func fleetInspection(args []string) (fleet.Inspection, error) {
	flags := flag.NewFlagSet("fleet validate", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	explain := flags.Bool("explain", false, "")
	var sel fleet.Selection
	var in fleet.Inspection
	pin := func(dst *string, name string) {
		flags.Func(name, "", func(value string) error {
			if value == "" || *dst != "" {
				return errors.New("empty or duplicate option")
			}
			*dst = value
			return nil
		})
	}
	pin(&sel.CodeCommit, "code")
	pin(&sel.InstalledCommit, "installed")
	pin(&sel.CommonDir, "common-dir")
	pin(&sel.RequiredProfile, "profile")
	pin(&in.Inventory.Facts.Origin.Host, "origin")
	pin(&in.ExpectedSHA256, "expect-sha256")
	if err := flags.Parse(args); err != nil || !*explain || flags.NArg() != 1 {
		return in, usagef("fleet validate: expected --explain [OPTIONS] FILE")
	}
	return fleetSource(in, sel, filepath.Clean(flags.Arg(0)))
}

func fleetSource(in fleet.Inspection, sel fleet.Selection, file string) (fleet.Inspection, error) {
	if sel.CodeCommit == "" && sel.InstalledCommit == "" && sel.CommonDir == "" && sel.RequiredProfile == "" {
		info, err := os.Lstat(file)
		if err != nil || !info.Mode().IsRegular() {
			return in, errors.New("fleet: expected regular draft file")
		}
		in.Draft, err = os.ReadFile(file)
		if err != nil {
			return in, errors.New("fleet: cannot read draft file")
		}
		return in, nil
	}
	absolute, err := filepath.Abs(file)
	if err != nil || sel.CodeCommit == "" || sel.CommonDir == "" ||
		!strings.HasSuffix(absolute, "/"+fleet.DeclarationPath) {
		return in, usagef("fleet: pinned inspection requires --code, --common-dir and .orrery/fleet.toml")
	}
	sel.Repository = filepath.Dir(filepath.Dir(absolute))
	in.Selection = &sel
	return in, nil
}

func quantity[T any](value *T) string {
	if value == nil {
		return "unknown"
	}
	return fmt.Sprint(*value)
}

func dimensions(amount fleet.Dimensions) string {
	return fmt.Sprintf(
		"cpu_cores=%s ram_bytes=%s gpu_count=%s vram_bytes=%s",
		quantity(amount.CPUCores),
		quantity(amount.RAMBytes),
		quantity(amount.GPUCount),
		quantity(amount.VRAMBytes),
	)
}

func explainProfile(out *strings.Builder, view fleet.ProfileExplanation) {
	profile := view.Redacted
	fmt.Fprintf(
		out,
		"profile %s argv=%q tree=%s base=%s permitted edits=%q\n",
		view.Name,
		profile.Argv,
		profile.Tree,
		profile.Base,
		profile.Edits,
	)
	if pins := view.Pins; pins != nil {
		code, decl := pins.GetCodeRevision(), pins.GetDeclaration()
		fmt.Fprintf(
			out,
			" code commit=%s tree=%s sha256=%s\n declaration commit=%s tree=%s blob=%s ref=%s lock sha256=%s\n",
			code.GetCommit(),
			code.GetTree(),
			code.GetSha256(),
			decl.GetCommit(),
			decl.GetTree(),
			decl.GetBlob(),
			pins.GetDeclarationRef(),
			pins.GetLockSha256(),
		)
	}
	fmt.Fprintf(
		out,
		" lock=%s entry=%s cache=%s (isolated by attempt or project + lock/tool/trust)\n",
		profile.Toolchain.Lock,
		profile.Toolchain.Entry,
		profile.Toolchain.Cache,
	)
	fmt.Fprintf(
		out,
		" portable=%q site-bound=%q locality=%s (origin binds authorized PC) routes=%+v\n",
		profile.Inputs.Portable,
		profile.Inputs.SiteBound,
		profile.Locality,
		profile.Routes,
	)
	fmt.Fprintf(
		out,
		" outputs=%q max_bytes=%d return=%s dump=%s\n",
		profile.Outputs.Paths,
		profile.Outputs.MaxBytes,
		profile.Outputs.Return,
		profile.Outputs.Dump,
	)
	fmt.Fprintf(out, " exclusive leases=%+v capabilities=%+v\n", profile.Exclusive, profile.Capabilities)
	fmt.Fprintf(
		out,
		" hard usable totals after limits (VRAM per device; shared heap counts once against RAM): %s\n optional estimates: %s\n",
		dimensions(profile.Minimum),
		dimensions(profile.Estimate),
	)
	for i, check := range view.Checks {
		fmt.Fprintf(
			out,
			" route[%d] effective totals: %s; advisory free: %s\n",
			i,
			dimensions(check.Usable),
			dimensions(check.Free),
		)
	}
	if len(view.Billing) == 0 {
		fmt.Fprintln(out, " price unknown; billable elapsed unknown")
	}
	for _, charge := range view.Billing {
		fmt.Fprintf(
			out,
			" price USD/hour=%s actual USD=%s billable elapsed=%s\n",
			quantity(charge.HourlyUSD),
			quantity(charge.ActualUSD),
			quantity(charge.Billable),
		)
	}
	for _, probe := range view.Probes {
		fmt.Fprintf(
			out,
			" synthetic %s: control pass, denied %s/%s\n",
			probe.Label,
			probe.Expected.Code,
			probe.Expected.Field,
		)
	}
}
