package upkeep

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// draftRole is the role text of a drafting step: the fixed upkeep intent, and how the return is made and checked.
//
//go:embed upkeep.md
var draftRole string

// DraftSchema is the schema a drafting step's return must match: its status, the epic contract it drafts when it drafts
// one, the open items the epic fixes, and each open item it sets aside with its reason.
//
//go:embed upkeep.json
var DraftSchema string

// roleUpkeep is the role a drafting step runs under, read from the machine's role file. A role file with no upkeep role
// runs it under the planner role, which drafts the contracts of the owner's epics.
const roleUpkeep = "upkeep"

// rolePlanner is the role upkeep falls back to.
const rolePlanner = "planner"

// projectFile is the path of the repository's project file, which the drafting prompt carries at the revision it drafts.
const projectFile = ".orrery/project.toml"

// endDone is the end a step row stores when its return passed every check, and the step ended done.
const endDone = "done"

// draftIDBytes is how many bytes of the digest a drafting step's id is made of: 16, which is the 32 hex digits a step id
// has.
const draftIDBytes = 16

// draftItem is one open ledger item a drafting prompt lists: the item as the store holds it, with its occurrences, oldest
// first.
type draftItem struct {
	item        store.FailureItem
	occurrences []store.FailureOccurrence
}

// draftReturn is a drafting step's return as the schema says it is: the contract it drafts, if any, the items it fixes and
// the items it sets aside. Its status is always done, so it is not read. The schema spells set_aside with an underscore,
// so the return is read field by field (decodeDraftReturn), not by tags.
type draftReturn struct {
	Contract json.RawMessage
	Items    []int64
	SetAside []draftSetAside
}

// draftSetAside is one item a drafting return sets aside, with the reason.
type draftSetAside struct {
	Item   int64  `json:"item"`
	Reason string `json:"reason"`
}

// draftID returns the id of the drafting step over repository at mark: 32 lowercase hex digits derived from both, so the
// same draft has the same id and a second start under it is refused.
func draftID(repository, mark string) string {
	sum := sha256.Sum256([]byte(repository + "\x00" + mark))
	return hex.EncodeToString(sum[:draftIDBytes])
}

// markItems returns the ids of the open items mark names, in the order mark lists them. The mark is the ledger mark
// UpkeepLedgerMark returns: "id:count" for each open item, joined by commas. An empty mark names none.
func markItems(mark string) ([]int64, error) {
	if mark == "" {
		return nil, nil
	}
	parts := strings.Split(mark, ",")
	ids := make([]int64, 0, len(parts))
	for _, part := range parts {
		id, _, _ := strings.Cut(part, ":")
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("ledger mark %q: item id %q: %w", mark, id, err)
		}
		ids = append(ids, n)
	}
	return ids, nil
}

// draftCheck returns the return check of a drafting step over repository that was offered the open items open and the
// set-aside items setAside. An item the return fixes may be open or set aside, and an item it sets aside must be open,
// with a reason; a line is given for each other. A contract gets the lines epics.Check refuses it with, which are the
// checks a contract's propose runs. ctx is the context those checks run under. A value that does not read is one line.
func draftCheck(
	ctx context.Context, epics DraftEpics, repository string, open, setAside []int64,
) func(value json.RawMessage) []string {
	return func(value json.RawMessage) []string {
		ret, err := decodeDraftReturn(value)
		if err != nil {
			return []string{"return: " + err.Error()}
		}
		var lines []string
		for _, id := range ret.Items {
			if !slices.Contains(open, id) && !slices.Contains(setAside, id) {
				lines = append(lines, notOfferedLine(id))
			}
		}
		for _, set := range ret.SetAside {
			switch {
			case slices.Contains(setAside, set.Item):
				lines = append(lines, fmt.Sprintf("item %d: already set aside, so it is not set aside again", set.Item))
			case !slices.Contains(open, set.Item):
				lines = append(lines, notOfferedLine(set.Item))
			case slices.Contains(ret.Items, set.Item):
				lines = append(
					lines,
					fmt.Sprintf("item %d: both fixed and set aside, so it is one or the other", set.Item),
				)
			case strings.TrimSpace(set.Reason) == "":
				lines = append(lines, fmt.Sprintf("item %d: a set aside needs a reason, in a sentence", set.Item))
			}
		}
		contract, present, err := decodeContract(ret.Contract)
		if err != nil {
			return append(lines, "contract: "+err.Error())
		}
		if !present {
			return lines
		}
		return append(lines, epics.Check(ctx, repository, contract)...)
	}
}

// notOfferedLine is the line a return gets for an item id it names that the drafting step was not offered.
func notOfferedLine(id int64) string {
	return fmt.Sprintf("item %d: not one of the failure items this drafting step was offered", id)
}

// setAsideIDs returns the item ids of sets, in the order they are listed.
func setAsideIDs(sets []store.UpkeepSetAside) []int64 {
	ids := make([]int64, 0, len(sets))
	for _, set := range sets {
		ids = append(ids, set.Item.ID)
	}
	return ids
}

// ReadoptCheck returns the function that gives a re-adopted drafting step its return check after a restart: draftCheck
// over the open items its running draft was offered, which are the ids its mark names, the set-aside items of the
// repository it drafts, and that repository. A set-aside item stays set aside while a draft runs, so the set-aside items
// now are the ones it was offered. A row with no running draft is an error, so the row is not re-adopted.
func ReadoptCheck(
	drafts DraftStore, epics DraftEpics,
) func(ctx context.Context, row store.StepRow) (func(json.RawMessage) []string, error) {
	return func(ctx context.Context, row store.StepRow) (func(json.RawMessage) []string, error) {
		running, err := drafts.RunningUpkeepDrafts(ctx)
		if err != nil {
			return nil, fmt.Errorf("list running upkeep drafts: %w", err)
		}
		i := slices.IndexFunc(running, func(draft store.UpkeepDraft) bool { return draft.Step == row.ID })
		if i < 0 {
			return nil, fmt.Errorf("drafting step %s has no running upkeep draft", row.ID)
		}
		offered, err := markItems(running[i].Mark)
		if err != nil {
			return nil, fmt.Errorf("upkeep draft %s: %w", row.ID, err)
		}
		setAside, err := drafts.SetAsideFailures(ctx, running[i].Repository)
		if err != nil {
			return nil, fmt.Errorf("read set aside failure items of %s: %w", running[i].Repository, err)
		}
		return draftCheck(
			context.WithoutCancel(ctx), epics, running[i].Repository, offered, setAsideIDs(setAside),
		), nil
	}
}

// decodeDraftReturn reads value as a drafting return. Each field is read on its own, so the schema's set_aside key is
// read as it is spelled. A field the return leaves out is zero.
func decodeDraftReturn(value json.RawMessage) (draftReturn, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(value, &fields); err != nil {
		return draftReturn{}, fmt.Errorf("read the drafting return: %w", err)
	}
	ret := draftReturn{Contract: fields["contract"]}
	if err := decodeField(fields, "items", &ret.Items); err != nil {
		return draftReturn{}, err
	}
	if err := decodeField(fields, "set_aside", &ret.SetAside); err != nil {
		return draftReturn{}, err
	}
	return ret, nil
}

// decodeField reads fields[key], when it is there, into into.
func decodeField(fields map[string]json.RawMessage, key string, into any) error {
	raw, ok := fields[key]
	if !ok {
		return nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("read the drafting return's %s: %w", key, err)
	}
	return nil
}

// decodeContract reads raw as the epic contract a drafting return carries, in protobuf JSON. present is false, with no
// contract and no error, when raw is missing or null.
func decodeContract(raw json.RawMessage) (*v1.EpicContract, bool, error) {
	text := bytes.TrimSpace(raw)
	if len(text) == 0 || string(text) == "null" {
		return nil, false, nil
	}
	var contract v1.EpicContract
	if err := protojson.Unmarshal(text, &contract); err != nil {
		return nil, false, fmt.Errorf("read the contract: %w", err)
	}
	return &contract, true, nil
}

// draftPrompt returns the prompt of a drafting step over repository at base: the role text, the open items with their
// occurrences, the set-aside items with the occurrences each gained since it was set aside, and the repository's project
// file, already made into the section that shows it.
func draftPrompt(repository, base string, items []draftItem, setAside []store.UpkeepSetAside, project string) string {
	var prompt strings.Builder
	prompt.WriteString(draftRole)
	prompt.WriteString("\n\n## Open failure items\n")
	fmt.Fprintf(&prompt, "The open failure-ledger items of %s, each with its occurrences, oldest first.\n", repository)
	fmt.Fprintf(&prompt, "Repository: %s. Revision: %s.\n\n", repository, base)
	for _, entry := range items {
		writeDraftItem(&prompt, entry)
	}
	prompt.WriteString("## Set-aside failure items\n")
	fmt.Fprintf(&prompt, "The failure-ledger items of %s set aside, each with the occurrences it gained since it was "+
		"set aside, oldest first. Name a set-aside item's id in items to take it back into the epic.\n\n", repository)
	if len(setAside) == 0 {
		prompt.WriteString("(none)\n\n")
	}
	for _, set := range setAside {
		writeSetAsideItem(&prompt, set)
	}
	prompt.WriteString("## Project file\n")
	prompt.WriteString(project)
	prompt.WriteString("\n")
	return prompt.String()
}

// writeDraftItem writes one open item of a drafting prompt: its id, identity, state, what it said, and each occurrence
// with its key lines.
func writeDraftItem(builder *strings.Builder, entry draftItem) {
	item := entry.item
	fmt.Fprintf(builder, "### Item %d\n", item.ID)
	writeIdentity(builder, item)
	fmt.Fprintf(builder, "- State: %s, %d occurrences, last changed %s\n",
		item.State, item.Occurrences, item.Changed.UTC().Format(time.RFC3339))
	fmt.Fprintf(builder, "- Said: %s\n", orNone(oneLine(item.Identity.Description)))
	builder.WriteString("- Occurrences, oldest first:\n")
	writeOccurrences(builder, entry.occurrences)
	builder.WriteString("\n")
}

// writeSetAsideItem writes one set-aside item of a drafting prompt: its id, identity, the reason and step it was set aside
// with, and each occurrence it gained since, with its key lines.
func writeSetAsideItem(builder *strings.Builder, set store.UpkeepSetAside) {
	fmt.Fprintf(builder, "### Item %d, set aside\n", set.Item.ID)
	writeIdentity(builder, set.Item)
	fmt.Fprintf(builder, "- Set aside %s by step %s, for: %s\n",
		set.At.UTC().Format(time.RFC3339), set.Step, orNone(oneLine(set.Reason)))
	builder.WriteString("- Occurrences since it was set aside, oldest first:\n")
	if len(set.Since) == 0 {
		builder.WriteString("  (none)\n")
	}
	writeOccurrences(builder, set.Since)
	builder.WriteString("\n")
}

// writeIdentity writes the identity line of item: its package, test, file, sign and kind.
func writeIdentity(builder *strings.Builder, item store.FailureItem) {
	fmt.Fprintf(builder, "- Identity: package %s, test %s, file %s, sign %s, kind %s\n",
		orNone(item.Identity.Package), orNone(item.Identity.Test), orNone(item.Identity.File),
		orNone(item.Identity.Sign), orNone(item.Identity.Kind))
}

// writeOccurrences writes each of occurrences as one line, with its key lines under it.
func writeOccurrences(builder *strings.Builder, occurrences []store.FailureOccurrence) {
	for _, occ := range occurrences {
		fmt.Fprintf(builder, "  - %s, epic %s, source %s, commit %s, ruling %s: %s\n",
			occ.Created.UTC().Format(time.RFC3339), occ.Epic, occ.Source, occ.Commit, occ.Ruling,
			orNone(oneLine(occ.Description)))
		if occ.KeyLines != "" {
			builder.WriteString("    key lines:\n")
			for _, line := range strings.Split(occ.KeyLines, "\n") {
				fmt.Fprintf(builder, "      %s\n", line)
			}
		}
	}
}

// oneLine returns text with each run of white space made one space, so a field lists on one line.
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// orNone returns text, or "(none)" when text is empty.
func orNone(text string) string {
	if text == "" {
		return "(none)"
	}
	return text
}

// projectSection returns the section of a drafting prompt that shows repository's project file at rev, read through host.
// A file that is not in the repository at rev, or that cannot be read, is said so in the section rather than refused, so
// the drafting step sees what the project file is.
func projectSection(ctx context.Context, host hostexec.Host, repository, rev string) string {
	text, found, err := readProjectFile(ctx, host, repository, rev)
	switch {
	case err != nil:
		return fmt.Sprintf("%s could not be read at %s: %v", projectFile, rev, err)
	case !found:
		return fmt.Sprintf("%s is not in the repository at %s.", projectFile, rev)
	}
	return fmt.Sprintf("%s at %s:\n```toml\n%s\n```\n", projectFile, rev, text)
}

// readProjectFile returns the project file of repository at rev, read through host, and whether the revision holds one.
func readProjectFile(ctx context.Context, host hostexec.Host, repository, rev string) (string, bool, error) {
	listing, err := host.Git(ctx, hostexec.GitCall{
		Dir: repository, Args: []string{"ls-tree", "--full-tree", rev, "--", projectFile},
	})
	if err != nil {
		return "", false, fmt.Errorf("list %s at %s: %w", projectFile, rev, err)
	}
	if len(bytes.TrimSpace(listing)) == 0 {
		return "", false, nil
	}
	text, err := host.Git(ctx, hostexec.GitCall{Dir: repository, Args: []string{"show", rev + ":" + projectFile}})
	if err != nil {
		return "", false, fmt.Errorf("read %s at %s: %w", projectFile, rev, err)
	}
	return string(text), true, nil
}
