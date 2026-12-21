package codex

import (
	"encoding/json"
	"encoding/json/jsontext"
	"maps"
	"slices"
	"strings"
)

const (
	schemaType   = "type"
	schemaNull   = "null"
	schemaObject = "object"
)

// Codex requests strict structured outputs. Every object must be closed and
// every property required. Retain a decoding plan for the fields whose wire
// representation differs from the step schema. The engine still validates the
// decoded result against the original schema.
type stepOutput struct {
	wire     object
	fields   map[string]*stepOutput
	items    *stepOutput
	omitNull bool
	encoded  bool
}

func compileOutput(cfg Config) *stepOutput {
	if !cfg.Step || cfg.Schema == "" || !json.Valid([]byte(cfg.Schema)) {
		return nil
	}
	var root object
	if !decodeNumber(cfg.Schema, &root) || root == nil {
		return nil
	}
	out := project(root, false)
	if out.encoded {
		// Responses requires an object at the root even when its keys are dynamic.
		out.wire = object{
			schemaType: schemaObject, "properties": object{"result": out.wire},
			"required": []string{"result"}, "additionalProperties": false,
		}
	}
	return out
}

// Keep a nullable type's original wire declaration while projecting its children.
// A union of distinct non-null shapes needs the JSON representation instead.
func valueKind(declared any) (kind string, nullable bool) {
	if name, ok := declared.(string); ok {
		return name, name == schemaNull
	}
	names, ok := declared.([]any)
	if !ok {
		return "", false
	}
	for _, item := range names {
		name, valid := item.(string)
		switch {
		case name == schemaNull:
			nullable = true
		case !valid || kind != "" && name != kind:
			return "", false
		default:
			kind = name
		}
	}
	return kind, nullable
}

func project(node object, optional bool) *stepOutput {
	out := &stepOutput{wire: maps.Clone(node)}
	// Keep the human-readable guidance, not schema dialect and example annotations.
	for _, key := range []string{"$schema", "default", "examples"} {
		delete(out.wire, key)
	}
	kind, nullable := valueKind(node[schemaType])
	switch kind {
	case schemaObject:
		out.closeObject(node)
	case "array":
		items, ok := node["items"].(object)
		if !ok {
			items = object{}
		}
		out.items = project(items, false)
		out.wire["items"] = out.items.wire
	case "":
		out.asJSON(node)
	}
	if optional && (out.encoded || !nullable) {
		out.omitNull = true
		out.wire = object{
			"anyOf":       []any{out.wire, object{schemaType: schemaNull}},
			"description": "Use null when omitted.",
		}
	}
	return out
}

func (out *stepOutput) closeObject(node object) {
	props, declared := node["properties"].(object)
	if extra, explicit := node["additionalProperties"]; extra != false && (explicit || !declared || len(props) == 0) {
		out.asJSON(node)
		return
	}
	out.fields = make(map[string]*stepOutput, len(props))
	required, hasRequired := node["required"].([]any)
	keys := slices.Sorted(maps.Keys(props))
	wire := make(object, len(props))
	for _, name := range keys {
		child, ok := props[name].(object)
		if !ok {
			out.asJSON(node)
			return
		}
		field := project(child, !hasRequired || !slices.Contains(required, any(name)))
		out.fields[name], wire[name] = field, field.wire
	}
	out.wire["properties"] = wire
	out.wire["required"] = keys
	out.wire["additionalProperties"] = false
}

// Values without a fixed set of keys cannot be expressed as strict objects.
// Carry just that value as JSON text, including its contract in the field help.
func (out *stepOutput) asJSON(node object) {
	out.encoded = true
	out.wire = object{
		schemaType:    "string",
		"description": "Encode as JSON text matching this schema: " + string(encode(node)),
	}
}

func decodeNumber(text string, dst any) bool {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	return decoder.Decode(dst) == nil
}

func (out *stepOutput) restore(value any) any {
	if out.encoded {
		if text, ok := value.(string); ok && json.Valid([]byte(text)) {
			return json.RawMessage(text)
		}
		return value
	}
	switch data := value.(type) {
	case object:
		for name, child := range out.fields {
			entry, present := data[name]
			if !present {
				continue
			}
			if entry == nil && child.omitNull {
				delete(data, name)
			} else {
				data[name] = child.restore(entry)
			}
		}
	case []any:
		if out.items != nil {
			for i, item := range data {
				data[i] = out.items.restore(item)
			}
		}
	}
	return value
}

func (out *stepOutput) result(answer string) json.RawMessage {
	// Let the engine report duplicate names before restoring through a map
	// can silently replace an earlier decision. The caller checked JSON syntax.
	if out == nil || !jsontext.Value(answer).IsValid() {
		return json.RawMessage(answer)
	}
	var value any
	if !decodeNumber(answer, &value) {
		return nil
	}
	if out.encoded {
		root, ok := value.(object)
		if !ok {
			return nil
		}
		value = root["result"]
	}
	return encode(out.restore(value))
}
