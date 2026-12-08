// Package magnumfixtures loads the Magnum fixtures that scripts/magnum-fixtures.mjs converts from the round 11 wireframe
// into testdata/magnum: the protojson of each answer in json/, named for the call it answers, with manifest.json naming each
// file's message and marking which of its data is real and which invented; and the protobuf binary of each orrery.v1 fixture
// beside it in binpb/. The Magnum calls are tested against these answers before they are served.
package magnumfixtures

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	// The orrery.v1 messages register their types here, so the message names the manifest gives resolve.
	_ "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// Root is the directory the fixtures are committed in, relative to this package: json/ holds the protojson and the manifest,
// and binpb/ holds the binary beside each orrery.v1 fixture.
const Root = "../../testdata/magnum"

// The formats a manifest entry names. A stream is a JSON array of its message, one element for each event.
const (
	FormatProtojson = "protojson"
	FormatStream    = "protojson-stream"
)

// Entry is one fixture as manifest.json names it: its file, its message, and what is real and what invented in it.
type Entry struct {
	File       string   `json:"file"`
	Message    string   `json:"message"`
	Format     string   `json:"format"`
	Scene      string   `json:"scene"`
	Real       string   `json:"real"`
	Invented   string   `json:"invented"`
	InvitedIDs []string `json:"invitedIds,omitempty"`
}

// readJSON reads one file of json/ under root. The path is checked by fs, which refuses any name that leaves the directory.
func readJSON(root, file string) ([]byte, error) {
	raw, err := fs.ReadFile(os.DirFS(root), path.Join("json", file))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	return raw, nil
}

// Manifest reads the fixtures' manifest from root.
func Manifest(root string) ([]Entry, error) {
	raw, err := readJSON(root, "manifest.json")
	if err != nil {
		return nil, err
	}
	var manifest struct {
		Fixtures []Entry `json:"fixtures"`
	}
	if err = json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("parse the manifest: %w", err)
	}
	return manifest.Fixtures, nil
}

// Decode reads a protojson fixture from root as the message its entry names. A stream decodes to each element of its array,
// in order. Unknown fields are an error, so a fixture that does not match its message fails here.
func Decode(root string, entry Entry) ([]proto.Message, error) {
	mt, err := protoregistry.GlobalTypes.FindMessageByName(protoreflect.FullName(entry.Message))
	if err != nil {
		return nil, fmt.Errorf("%s: message %q: %w", entry.File, entry.Message, err)
	}
	raw, err := readJSON(root, entry.File)
	if err != nil {
		return nil, err
	}
	var elements []json.RawMessage
	switch entry.Format {
	case FormatProtojson:
		elements = []json.RawMessage{raw}
	case FormatStream:
		if err = json.Unmarshal(raw, &elements); err != nil {
			return nil, fmt.Errorf("%s: a stream is a JSON array: %w", entry.File, err)
		}
	default:
		return nil, fmt.Errorf("%s has format %q, which is not a protobuf message", entry.File, entry.Format)
	}
	msgs := make([]proto.Message, 0, len(elements))
	for i, element := range elements {
		msg := mt.New().Interface()
		if err = protojson.Unmarshal(element, msg); err != nil {
			return nil, fmt.Errorf("%s: element %d as %s: %w", entry.File, i, entry.Message, err)
		}
		msgs = append(msgs, msg)
	}
	return msgs, nil
}

// Encode writes decoded messages as protobuf binary, deterministically. A stream's messages are each framed by their length,
// as protowire frames a length-delimited field, so the stream reads back in order.
func Encode(msgs []proto.Message, stream bool) ([]byte, error) {
	var out []byte
	for i, msg := range msgs {
		enc, err := proto.MarshalOptions{Deterministic: true}.Marshal(msg)
		if err != nil {
			return nil, fmt.Errorf("encode message %d: %w", i, err)
		}
		if stream {
			out = protowire.AppendBytes(out, enc)
		} else {
			out = append(out, enc...)
		}
	}
	return out, nil
}

// BinaryPath is where the binary of an orrery.v1 fixture is committed: beside it, in binpb/, under the same name.
func BinaryPath(root string, entry Entry) string {
	return filepath.Join(root, "binpb", strings.TrimSuffix(entry.File, ".json")+".binpb")
}

// SigilCode is one conversation code and the name the wireframe gives it.
type SigilCode struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// SigilParts reads the names of the sigil parts, in the wireframe's order.
func SigilParts(root string) ([]string, error) {
	raw, err := readJSON(root, "sigil_parts.json")
	if err != nil {
		return nil, err
	}
	var names struct {
		Parts []string `json:"parts"`
	}
	if err = json.Unmarshal(raw, &names); err != nil {
		return nil, fmt.Errorf("parse sigil_parts.json: %w", err)
	}
	return names.Parts, nil
}

// SigilCodes reads the conversation codes, in the wireframe's order.
func SigilCodes(root string) ([]SigilCode, error) {
	raw, err := readJSON(root, "sigil_codes.json")
	if err != nil {
		return nil, err
	}
	var names struct {
		Codes []SigilCode `json:"codes"`
	}
	if err = json.Unmarshal(raw, &names); err != nil {
		return nil, fmt.Errorf("parse sigil_codes.json: %w", err)
	}
	return names.Codes, nil
}
