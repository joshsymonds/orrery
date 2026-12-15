package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func validatePreparedOverrides(row ChangeRow, change *v1.DeliveryChange) error {
	spec, err := DeliverySpecification(change)
	if err != nil {
		return err
	}
	var overrides *proof.Overrides
	if row.ProofPin != nil {
		overrides = row.ProofPin.Overrides
	}
	if !proto.Equal(spec.GetProofOverrides(), overrides) {
		return fmt.Errorf("prepared change %s has different proof overrides", row.ID)
	}
	return nil
}

type executionPin struct {
	proof.Pin
	Writer *WriterUpgrade  `json:"writer,omitempty"`
	Stages *proof.StagePin `json:"stages,omitempty"`
}

func insertProofPin(ctx context.Context, queries *sqlcgen.Queries, row ChangeRow) error {
	pin := row.ProofPin
	if row.ProofStages != nil {
		if _, err := row.ProofStages.Policy(pin); err != nil {
			return fmt.Errorf("stage policy: %w", err)
		}
	}
	if pin == nil {
		return nil
	}
	if pin.Base != row.Base || pin.Repository != row.Repository || pin.Host != row.Host {
		return fmt.Errorf("proof pin does not match prepared execution")
	}
	if err := pin.Validate(); err != nil {
		return fmt.Errorf("invalid proof pin: %w", err)
	}
	data, err := json.Marshal(executionPin{Pin: *pin, Stages: row.ProofStages, Writer: row.WriterUpgrade})
	if err != nil {
		return fmt.Errorf("encode pin: %w", err)
	}
	if err = queries.InsertProofPin(
		ctx,
		sqlcgen.InsertProofPinParams{
			ChangeID:  row.ID,
			Version:   int64(pin.Version),
			GitObject: pin.GitObject,
			Sha256:    pin.SHA256,
			PinJson:   data,
		},
	); err != nil {
		return fmt.Errorf("store pin: %w", err)
	}
	return nil
}

func loadProofPin(ctx context.Context, queries *sqlcgen.Queries, row *ChangeRow) error {
	stored, err := queries.GetProofPin(ctx, row.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read pin: %w", err)
	}
	var pin executionPin
	if err = json.Unmarshal(stored.PinJson, &pin); err != nil {
		return fmt.Errorf("decode pin: %w", err)
	}
	if stored.Version != int64(pin.Version) || stored.GitObject != pin.GitObject || stored.Sha256 != pin.SHA256 {
		return fmt.Errorf("proof pin identity mismatch")
	}
	if err = proof.CheckVersion(pin.Version); err != nil {
		return fmt.Errorf("read pin version: %w", err)
	}
	if pin.Stages != nil {
		if _, err = pin.Stages.Policy(&pin.Pin); err != nil {
			return fmt.Errorf("read policy: %w", err)
		}
	}
	if pin.Writer != nil {
		if pin.Stages != nil || pin.Writer.AgreementBase == "" {
			return proof.ErrIntegrity
		}
		if _, err = pin.Writer.Policy.Policy(&pin.Pin); err != nil {
			return fmt.Errorf("read writer policy: %w", err)
		}
	}
	row.ProofPin, row.ProofStages, row.WriterUpgrade = &pin.Pin, pin.Stages, pin.Writer
	return nil
}
