package enginehost

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/joshsymonds/orrery/internal/grants"
)

// Rebuild references only from the controller's first line on the stored
// step. A new board can have a different run at the same position.
const hostEpicField = "epic"
const hostRunField = "run"
const hostHeader = "Host offers: "

type hostPin struct {
	Waiting []string `json:"waiting,omitempty"`
	Runs    []string `json:"runs,omitempty"`
	Named   bool     `json:"named,omitempty"`
}

func hostOffers(board grants.Board, wake grants.WardenWake) hostPin {
	var pin hostPin
	for _, wait := range board.Waiting {
		pin.Waiting = append(pin.Waiting, wait.Request)
	}
	for _, run := range ruledRuns(board, wake) {
		pin.Runs = append(pin.Runs, run.Grant)
	}
	// Keep the complete queue addressable by the board tool when the index
	// cannot be displayed safely in the existing presentation budget.
	line := schemaJSON(pin)
	if len(line) > judgeBoardBytes || judgeSafe(line) != line {
		return hostPin{Named: true}
	}
	return pin
}

func (p hostPin) instructions() string {
	if p.Named {
		return "Use waiting request IDs for requests and the exceptional grant ID for run. Read omitted rows with warden_board.\n"
	}
	text := "Use zero-based indexes into Host offers. requests indexes waiting in your chosen order. "
	switch len(p.Runs) {
	case 0:
		return text + "No exceptional run is offered.\n"
	case 1:
		return text + "Run choices apply to the sole exceptional grant. Omit run.\n"
	default:
		return text + "For a run choice give run, its index in runs.\n"
	}
}

func (p hostPin) decode(raw json.RawMessage) (WardenReturn, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return WardenReturn{}, fmt.Errorf("read host ruling: %w", err)
	}
	var ret WardenReturn
	if p.Named {
		if err := json.Unmarshal(raw, &ret); err != nil {
			return ret, fmt.Errorf("read host names: %w", err)
		}
	} else {
		var err error
		ret, err = p.indexed(raw)
		if err != nil {
			return ret, err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if !hostField(ret.Choice, name) {
			return ret, fmt.Errorf("omit %s for %s", name, ret.Choice)
		}
	}
	if fields["nextCheckSeconds"] != nil && ret.NextCheckSeconds == 0 {
		return ret, errors.New("omit nextCheckSeconds for no check")
	}
	if fields["cleared"] != nil && !ret.Cleared {
		return ret, errors.New("omit cleared unless clearing a notice")
	}
	return ret, nil
}

func runChoice(c WardenChoice) bool {
	return c == WardenLetRun || c == WardenRerun || c == WardenMove || c == WardenStop || c == WardenRecovery
}

func hostField(c WardenChoice, name string) bool {
	switch name {
	case statusField, "choice", reasonKey, "nextCheckSeconds":
		return true
	case "requests":
		return c == WardenReorder || c == WardenAdmit
	case "capture":
		return c == WardenCancel
	case hostEpicField, "briefs", "ask":
		return c == WardenAsk
	case "cause", "words":
		return c == WardenTell || c == WardenReport
	case "cleared":
		return c != WardenTell
	case hostRunField:
		return runChoice(c)
	case "host":
		return c == WardenMove
	}
	return false
}

func (p hostPin) indexed(raw json.RawMessage) (WardenReturn, error) {
	var selected struct {
		WardenReturn
		Run      *int  `json:"run"`
		Requests []int `json:"requests"`
	}
	if err := json.Unmarshal(raw, &selected); err != nil {
		return WardenReturn{}, fmt.Errorf("use offered indexes: %w", err)
	}
	ret := selected.WardenReturn
	for _, i := range selected.Requests {
		if !offeredIndex(i, len(p.Waiting)) {
			return ret, fmt.Errorf("unknown waiting index %d", i)
		}
		ret.Requests = append(ret.Requests, p.Waiting[i])
	}
	if selected.Run != nil {
		if !offeredIndex(*selected.Run, len(p.Runs)) {
			return ret, errors.New("unknown exceptional run index")
		}
		ret.Run = p.Runs[*selected.Run]
	}
	if len(p.Runs) == 1 && runChoice(ret.Choice) {
		if selected.Run != nil {
			return ret, errors.New("omit run for the sole exceptional grant")
		}
		ret.Run = p.Runs[0]
	}

	return ret, nil
}

func (p hostPin) schema(offers map[string]ExceptionalRun) string {
	choices := wardenChoiceOrder()
	if len(offers) > 0 {
		choices = append(choices, WardenRecovery)
	}
	if !p.Named && len(p.Runs) == 0 {
		choices = slices.DeleteFunc(choices, runChoice)
	}
	kind := "integer"
	if p.Named {
		kind = "string"
	}
	var run string
	if p.Named || len(p.Runs) > 1 {
		run = fmt.Sprintf(`"run":{"type":"%s","description":"exceptional run reference from Host offers"},`, kind)
	}
	return fmt.Sprintf(wardenSchema, schemaJSON(choices), run, kind)
}
