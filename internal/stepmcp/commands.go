package stepmcp

import (
	"context"
	"errors"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

const commandInstructions = `
Use run_command with literal argv and stable operationId. Read by ID with optional await:true or cancel:true.
Default to the current host. For heavy or long work add schedule:{cpus,memoryMib}. Pin with host.
Fresh by default. With schedule, opt into top-level reuse:true to join or reuse eligible equivalent work. A miss runs. Keep timing and effects fresh.`

// WithCommands enables durable commands for a conversation or commissioned role.
func WithCommands(client enginev1connect.CommandsClient) Option {
	return func(s *serverOptions) { s.runs = client }
}

func commandTools(set serverOptions) ([]Tool, error) {
	if set.runs == nil {
		return nil, nil
	}
	var description string
	switch set.deliveryRole {
	case "":
		description = "Run literal argv here or on a specific host. Cross-host copies are disposable. " +
			"Use schedule:{} for .orrery.toml defaults. For first use or expanded access, cite the latest owner message in full as ownerInstruction only when it requests project scheduling. " +
			"For Director evidence add designId and generation " +
			"with revision (accepted Candidate ID) or release and destination."
	case directorRole, engineerRole, "Implementer", shipperRole, "delivery":
		description = "Submit argv or read by ID."
	case experimentRole:
		description = "Run one Candidate probe at a time with await:true. Cite its operationId."
	default:
		return nil, nil
	}
	schema, err := requestSchema(&v1.RunCommandRequest{}, set.deliveryRole)
	if err != nil {
		return nil, err
	}
	return []Tool{
		{
			Name:        "run_command",
			Step:        set.deliveryRole != "",
			Description: description,
			InputSchema: schema,
			Handler: func(ctx context.Context, call Call) (ToolResult, error) {
				return deliveryResult(
					CallDelivery(ctx, set.clock, set.runs.RunCommand, call.Arguments, CheckRunCommand),
				)
			},
		},
	}, nil
}

// CheckRunCommand checks the shared CLI and tool inputs. The controller decides authority and eligibility.
func CheckRunCommand(q *v1.RunCommandRequest) error {
	switch {
	case q.Reuse && q.Schedule == nil:
		return errors.New("reuse requires schedule")
	case q.OwnerInstruction != "" && (q.Schedule == nil || q.DesignId != "" || len(q.Argv) == 0):
		return errors.New("ownerInstruction needs an ordinary scheduled command")
	case q.Schedule != nil && !validResources(q):
		return errors.New("schedule requires positive cpus and memoryMib")
	case (q.DesignId == "") != (q.Generation == 0) || q.Generation < 0:
		return errors.New("supply designId and a positive generation together")
	case q.Cancel && len(q.Argv) > 0:
		return errors.New("cancel by operationId without argv")
	}
	return nil
}

func validResources(q *v1.RunCommandRequest) bool {
	n := q.Schedule
	return n.Cpus > 0 && n.MemoryMib > 0 || q.DesignId == "" && n.Cpus == 0 && n.MemoryMib == 0
}

// Command fields follow the session's role. A conversation can also direct its own Designs.
func commandField(role, field string) bool {
	switch field {
	case "directory", designIDField, generationField, instructionField:
		return role == ""
	case "readback":
		return role == shipperRole
	case "release", "destination":
		return role == "" || role == directorRole
	case revisionRole:
		return role == "" || role == directorRole || role == engineerRole
	case "schedule", "reuse":
		return role != experimentRole
	default:
		return true
	}
}
