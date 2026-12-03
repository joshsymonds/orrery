package stage

import (
	"context"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/contracttext"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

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

// packet is what a steelman pass reads of a design: the text of its contracts and drafts, the repositories they are
// based in, in the order they first appear, and the reads the text makes.
type packet struct {
	text         string
	repositories []packetRepository
	reads        []packetRead
}

// designPacket returns the packet a steelman pass checks the design record with: each contract of the design in
// position order at its newest version, then each draft of the design in created order, each rendered by
// contracttext.Render with only the decisions still open, then the design's order when any contract starts after
// another (see orderText). It also returns every repository those contracts and drafts
// are based in, in the order they first appear, so a design that spans repositories is read in each; the pass runs in
// the first that has a checkout (packetCheckouts). And it returns the reads the packet makes: one for each contract and draft it holds, at the version it
// holds. A design holding neither has no packet, and is refused as a failed precondition.
func (s *Service) designPacket(ctx context.Context, record store.DesignRecord) (packet, error) {
	var blocks []string
	var out packet
	for _, member := range record.Contracts {
		block, version, err := s.contractBlock(ctx, member.ID)
		if err != nil {
			return packet{}, internalError(err)
		}
		blocks = append(blocks, block)
		out.reads = append(out.reads, packetRead{contract: member.ID, version: version})
		out.repositories = withRepository(out.repositories, member.Repository, member.ID)
	}
	drafts, err := s.cfg.Store.DesignDrafts(ctx, record.ID)
	if err != nil {
		return packet{}, internalError(fmt.Errorf("list drafts of design %s: %w", record.ID, err))
	}
	for _, draft := range drafts {
		contract, decodeErr := packetContract(draft.Body)
		if decodeErr != nil {
			return packet{}, internalError(fmt.Errorf("draft %s: %w", draft.ID, decodeErr))
		}
		blocks = append(blocks, contracttext.Render(contract, openDecisions(draft.Decisions)))
		out.reads = append(out.reads, packetRead{contract: draft.ID, version: 0})
		out.repositories = withRepository(out.repositories, draft.Repository, draft.ID)
	}
	if len(blocks) == 0 {
		return packet{}, refuse(connect.CodeFailedPrecondition,
			fmt.Sprintf("steelman: design %s holds no contract or draft to steelman", record.ID))
	}
	if order := orderText(record.Contracts); order != "" {
		blocks = append(blocks, order)
	}
	out.text = strings.Join(blocks, "\n")
	return out, nil
}

// orderText renders the order of a design's contracts: a heading, then one line for each edge, naming the contract,
// the contract it starts after, and the edge's reason when it has one. It is empty when no contract starts after
// another.
func orderText(contracts []store.DesignContract) string {
	var lines []string
	for _, member := range contracts {
		for _, edge := range member.StartsAfter {
			line := fmt.Sprintf("- %s starts after %s", member.ID, edge.After)
			if edge.Reason != "" {
				line += ": " + edge.Reason
			}
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "## The design's order\n\n" + strings.Join(lines, "\n") + "\n"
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

// contractBlock returns the rendering of the contract id at its newest version, with its open decisions, and the number
// of that version.
func (s *Service) contractBlock(ctx context.Context, id string) (string, int64, error) {
	record, err := s.cfg.Store.Contract(ctx, id)
	if err != nil {
		return "", 0, fmt.Errorf("read contract %s: %w", id, err)
	}
	newest, ok := newestVersion(record.Versions)
	if !ok {
		return "", 0, fmt.Errorf("contract %s has no version", id)
	}
	contract, err := packetContract(newest.Body)
	if err != nil {
		return "", 0, fmt.Errorf("contract %s version %d: %w", id, newest.Version, err)
	}
	return contracttext.Render(contract, openDecisions(newest.Decisions)), newest.Version, nil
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
