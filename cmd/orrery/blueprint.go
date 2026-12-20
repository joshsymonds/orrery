package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/blueprint"
	"github.com/joshsymonds/orrery/internal/blueprint/outline"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

const blueprintForms = `check FILE
  blueprint check-package FILE [REPOSITORY]
  blueprint extract FILE REPOSITORY BLUEPRINT_ID INDEX OUTPUT

A package is EpicContract JSON with blueprints and requirements (id alone suffices).
check-package checks the mappings and pin format. Supply a local repository to verify the files too.
extract copies one pinned file by zero-based reference index to a new, non-executable file.
Both commands ignore any repository path inside FILE.`

// blueprintCommand opens no socket or store. The caller chooses any local repository and output path.
func blueprintCommand(args []string, stderr io.Writer) error {
	switch {
	case len(args) == 2 && args[0] == "check":
		return checkOutline(args[1], stderr)
	case (len(args) == 2 || len(args) == 3) && args[0] == "check-package",
		len(args) == 6 && args[0] == "extract":
		if err := blueprintPackage(context.Background(), args); err != nil {
			return fmt.Errorf("blueprint %s %s: %w", args[0], args[1], err)
		}
		return nil
	default:
		return usagef("blueprint: want %s", blueprintForms)
	}
}

func blueprintPackage(ctx context.Context, args []string) error {
	data, err := os.ReadFile(filepath.Clean(args[1]))
	if err != nil {
		return fmt.Errorf("read package: %w", err)
	}
	var contract v1.EpicContract
	if err := protojson.Unmarshal(data, &contract); err != nil {
		return fmt.Errorf("decode EpicContract JSON: %w", err)
	}
	if len(contract.GetBlueprints()) == 0 {
		return errors.New("package has no blueprints")
	}
	if len(args) == 2 {
		return errors.Join(blueprint.Validate(&contract))
	}
	contract.Repository = args[2]
	host := hostexec.NewLocal()
	if args[0] == "check-package" {
		return errors.Join(blueprint.VerifyReferences(ctx, host, &contract))
	}
	index, err := strconv.Atoi(args[4])
	if err != nil {
		return fmt.Errorf("reference index: %w", err)
	}
	content, err := blueprint.ReadReference(ctx, host, &contract, args[3], index, 0)
	if err != nil {
		return fmt.Errorf("reference: %w", err)
	}
	return writeReference(args[5], content)
}

func writeReference(path string, content []byte) error {
	file, err := os.OpenFile(filepath.Clean(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create reference: %w", err)
	}
	_, err = file.Write(content)
	if err = errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("write reference: %w", errors.Join(err, os.Remove(file.Name())))
	}
	return nil
}

// checkOutline names each fault on stderr with its file and line.
func checkOutline(file string, stderr io.Writer) error {
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return fmt.Errorf("blueprint check: %w", err)
	}
	if _, err := outline.Parse(string(data)); err != nil {
		var faults outline.ParseError
		if !errors.As(err, &faults) {
			return fmt.Errorf("blueprint check: %w", err)
		}
		for _, f := range faults {
			if _, err := fmt.Fprintf(stderr, "%s:%d: %s\n", file, f.Line, f.Reason); err != nil {
				return fmt.Errorf("blueprint check: %w", err)
			}
		}
		return statusError{code: exitFailure}
	}
	return nil
}
