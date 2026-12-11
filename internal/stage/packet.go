package stage

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/contracttext"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// draftState is the state a sibling draft's brief line names, in place of a contract's state.
const draftState = "draft"

// siblingsCommand is the line that tells the pass it may print any sibling whole at its newest version.
const siblingsCommand = "Print any of them whole at its newest version with `orrery contract get <id> --newest`.\n"

// packetRead is a contract a steelman pass reads through its packet: the contract's id, and the version the packet
// holds of it, which is its newest version's number, or 0 for a draft.
type packetRead struct {
	contract string
	version  int64
}

// packetRepository is a repository a design's contracts or drafts are based in, with the ids of those contracts and
// drafts in packet order.
type packetRepository struct {
	path      string
	contracts []string
}

// packet is what a steelman pass reads of a design: the text of the contract or draft it tests, its siblings and the
// order that names it, the repositories the design's contracts and drafts are based in, in the order they first appear
// with the tested contract's repository first, and the reads the text makes.
type packet struct {
	text         string
	repositories []packetRepository
	reads        []packetRead
}

// packetOf returns the packet a steelman pass on contract checks the design record with: contract whole at its newest
// version, or the draft whole, each with the decisions still open and then the decisions already answered, each with
// its answer and who gave it (testedText); then a brief line for each other contract in position order and each other
// draft in created order (siblingsText); then the design's order, for only the edges that name contract (orderText).
// It also returns every repository the design's contracts and drafts are based in, the repository of contract first,
// so the pass runs in it when it has a checkout (packetCheckouts). And it returns the one read the packet makes, of
// contract at the version the packet holds.
func (s *Service) packetOf(ctx context.Context, record store.DesignRecord, contract string) (packet, error) {
	tested, version, err := s.testedText(ctx, record, contract)
	if err != nil {
		return packet{}, err
	}
	siblings, err := s.siblingsText(ctx, record, contract)
	if err != nil {
		return packet{}, err
	}
	blocks := []string{tested}
	if siblings != "" {
		blocks = append(blocks, siblings)
	}
	if order := orderText(record, contract); order != "" {
		blocks = append(blocks, order)
	}
	return packet{
		text:         strings.Join(blocks, "\n"),
		repositories: repositoriesOf(record, contract),
		reads:        []packetRead{{contract: contract, version: version}},
	}, nil
}

// testedText returns the rendering of contract, the contract or draft a pass tests, whole, and the version the packet
// holds of it: the newest version's number, or 0 for a draft. The contract's own sections ask only the decisions still
// open. After them comes a section that gives each decision already answered, with its answer and who gave it
// (answeredText), so a pass reads what the owner has decided as well as what is still asked.
func (s *Service) testedText(ctx context.Context, record store.DesignRecord, contract string) (string, int64, error) {
	body, decisions, version, err := s.testedContract(ctx, record, contract)
	if err != nil {
		return "", 0, internalError(err)
	}
	text := contracttext.Render(body, openDecisions(decisions))
	answered, err := s.answeredText(ctx, record.ID, contract, decisions)
	if err != nil {
		return "", 0, internalError(err)
	}
	if answered != "" {
		text += "\n" + answered
	}
	return text, version, nil
}

// testedContract returns the body and the decisions of contract, the contract or draft a pass tests, and the version
// they are read at: the newest version's and its number, or the draft's and 0. A contract that is neither a contract
// nor a draft of the design is an error.
func (s *Service) testedContract(
	ctx context.Context, record store.DesignRecord, contract string,
) (*v1.EpicContract, []store.ContractDecision, int64, error) {
	if designHolds(record, contract) {
		body, newest, err := s.newestContract(ctx, contract)
		if err != nil {
			return nil, nil, 0, err
		}
		return body, newest.Decisions, newest.Version, nil
	}
	for _, draft := range record.Drafts {
		if draft.ID != contract {
			continue
		}
		body, err := packetContract(draft.Body)
		if err != nil {
			return nil, nil, 0, fmt.Errorf("draft %s: %w", draft.ID, err)
		}
		return body, draft.Decisions, 0, nil
	}
	return nil, nil, 0, fmt.Errorf("steelman: %s is not a contract or draft of design %s", contract, record.ID)
}

// siblingsText returns the section that gives each other contract and draft of the design as one brief line: its id,
// its title, its state (draftState for a draft) and the first sentence of its intent. The contracts come in position
// order and the drafts in created order. The section ends with siblingsCommand, which names the command that prints any
// of them whole. It is empty when the design holds no other contract or draft.
func (s *Service) siblingsText(ctx context.Context, record store.DesignRecord, contract string) (string, error) {
	var lines []string
	for _, member := range record.Contracts {
		if member.ID == contract {
			continue
		}
		body, _, err := s.newestContract(ctx, member.ID)
		if err != nil {
			return "", internalError(err)
		}
		lines = append(lines, briefLine(member.ID, member.Title, member.State, body.GetIntent()))
	}
	for _, draft := range record.Drafts {
		if draft.ID == contract {
			continue
		}
		body, err := packetContract(draft.Body)
		if err != nil {
			return "", internalError(fmt.Errorf("draft %s: %w", draft.ID, err))
		}
		lines = append(lines, briefLine(draft.ID, draft.Title, draftState, body.GetIntent()))
	}
	if len(lines) == 0 {
		return "", nil
	}
	return "## The design's other contracts and drafts\n" + strings.Join(lines, "") + "\n" + siblingsCommand, nil
}

// briefLine returns the line that gives a sibling of the tested contract: its id, its title and state in parentheses,
// and the first sentence of its intent after them when the intent has one.
func briefLine(id, title, state, intent string) string {
	line := fmt.Sprintf("- %s (%s, %s)", id, title, state)
	if sentence := firstSentence(intent); sentence != "" {
		line += ": " + sentence
	}
	return line + "\n"
}

// firstSentence returns the first sentence of text: its words up to the first full stop, question mark or exclamation
// mark that ends a word, with every run of whitespace, newlines included, made a single space. Text with no such mark is
// returned whole.
func firstSentence(text string) string {
	flat := strings.Join(strings.Fields(text), " ")
	for i, r := range flat {
		if (r == '.' || r == '?' || r == '!') && (i+1 == len(flat) || flat[i+1] == ' ') {
			return flat[:i+1]
		}
	}
	return flat
}

// orderText renders the edges of the design's order that name contract: each edge whose contract starts after contract
// or that contract starts after. An edge joins contracts and drafts alike, so the edges of the design's contracts come
// first, in position order, and then those of its drafts, in created order. A line names the contract, the contract it
// starts after, and the edge's reason when it has one. The text is a heading and those lines, and is empty when no edge
// names contract.
func orderText(record store.DesignRecord, contract string) string {
	lines := make([]string, 0, len(record.Contracts)+len(record.Drafts))
	for _, member := range record.Contracts {
		lines = append(lines, orderLines(member.ID, member.StartsAfter, contract)...)
	}
	for _, draft := range record.Drafts {
		lines = append(lines, orderLines(draft.ID, draft.StartsAfter, contract)...)
	}
	if len(lines) == 0 {
		return ""
	}
	return "## The design's order\n\n" + strings.Join(lines, "\n") + "\n"
}

// orderLines returns the order lines of member, a contract or draft of the design, for the packet of contract: one for
// each edge of member that names contract, which is every edge of member when member is contract.
func orderLines(member string, edges []store.DesignEdgeReason, contract string) []string {
	var lines []string
	for _, edge := range edges {
		if member != contract && edge.After != contract {
			continue
		}
		line := fmt.Sprintf("- %s starts after %s", member, edge.After)
		if edge.Reason != "" {
			line += ": " + edge.Reason
		}
		lines = append(lines, line)
	}
	return lines
}

// repositoriesOf returns the repositories the design's contracts and drafts are based in, each with the contracts and
// drafts based in it. They come in the order they first appear in packet order, which lists the contracts in position
// order and then the drafts in created order, except that the repository of contract comes first, so the pass runs in
// it when it has a checkout.
func repositoriesOf(record store.DesignRecord, contract string) []packetRepository {
	var repositories []packetRepository
	for _, member := range record.Contracts {
		repositories = withRepository(repositories, member.Repository, member.ID)
	}
	for _, draft := range record.Drafts {
		repositories = withRepository(repositories, draft.Repository, draft.ID)
	}
	for i, repository := range repositories {
		if slices.Contains(repository.contracts, contract) {
			rest := slices.Delete(repositories, i, i+1)
			return slices.Insert(rest, 0, repository)
		}
	}
	return repositories
}

// withRepository returns repositories with contract added to the entry of path, and a new entry for path appended when
// none holds it.
func withRepository(repositories []packetRepository, path, contract string) []packetRepository {
	for i := range repositories {
		if repositories[i].path == path {
			repositories[i].contracts = append(repositories[i].contracts, contract)
			return repositories
		}
	}
	return append(repositories, packetRepository{path: path, contracts: []string{contract}})
}

// repositoriesText returns the lines that open a steelman pass's packet: each repository the design's contracts and
// drafts are based in, where the pass reads it, which is places at the same index, and the contracts and drafts based
// in it. The first is the pass's working directory.
func repositoriesText(repositories []packetRepository, places []string) string {
	var builder strings.Builder
	builder.WriteString("Repositories: the design's contracts and drafts are based in these repositories. Read each " +
		"contract's code in its own repository.\n")
	for i, repository := range repositories {
		fmt.Fprintf(&builder, "- %s (%s): %s\n", repository.path, places[i], strings.Join(repository.contracts, ", "))
	}
	builder.WriteString("\n")
	return builder.String()
}

// newestContract returns the contract id at its newest version, decoded, and that version.
func (s *Service) newestContract(ctx context.Context, id string) (*v1.EpicContract, store.ContractVersion, error) {
	record, err := s.cfg.Store.Contract(ctx, id)
	if err != nil {
		return nil, store.ContractVersion{}, fmt.Errorf("read contract %s: %w", id, err)
	}
	newest, ok := newestVersion(record.Versions)
	if !ok {
		return nil, store.ContractVersion{}, fmt.Errorf("contract %s has no version", id)
	}
	body, err := packetContract(newest.Body)
	if err != nil {
		return nil, store.ContractVersion{}, fmt.Errorf("contract %s version %d: %w", id, newest.Version, err)
	}
	return body, newest, nil
}

// newestVersion returns the version of versions with the highest number, and false when there is none.
func newestVersion(versions []store.ContractVersion) (store.ContractVersion, bool) {
	if len(versions) == 0 {
		return store.ContractVersion{}, false
	}
	newest := versions[0]
	for _, version := range versions[1:] {
		if version.Version > newest.Version {
			newest = version
		}
	}
	return newest, true
}

// packetContract decodes the EpicContract a stored body holds, in protobuf JSON.
func packetContract(body string) (*v1.EpicContract, error) {
	var contract v1.EpicContract
	if err := protojson.Unmarshal([]byte(body), &contract); err != nil {
		return nil, fmt.Errorf("decode body: %w", err)
	}
	return &contract, nil
}

// openDecisions returns the decisions still open among decisions, the ones a packet asks the owner to answer, as
// contract decision messages.
func openDecisions(decisions []store.ContractDecision) []*v1.ContractDecision {
	var open []*v1.ContractDecision
	for _, decision := range decisions {
		if decision.Answer != "" {
			continue
		}
		open = append(open, &v1.ContractDecision{
			Id: decision.ID, Question: decision.Question, Options: decision.Options,
			Recommendation: decision.Recommendation, Reason: decision.Reason, Row: decision.Row,
		})
	}
	return open
}
