package codex_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/codex"
	"github.com/joshsymonds/orrery/internal/engine/session"
)

// The engine offers optional properties, including optional fields inside upkeep findings.
// Codex sends outputSchema as a strict Responses schema. Omission uses a wire-only null.
func TestNativeStrictStepSchema(t *testing.T) {
	t.Parallel()
	cfg := config()
	cfg.Step = true
	cfg.Schema = `{"type":"object","required":["status","needed"],"properties":{
		"status":{"type":"string","enum":["done","blocked"]},
		"needed":{"type":["string","null"]},
		"reason":{"type":"string","enum":["old","new"]},
		"findings":{"type":"array","items":{"type":"object","required":["file"],"properties":{
			"file":{"type":"string"},"line":{"type":"integer"}
		}}}
	}}`
	p := held(t, boot)
	d, err := codex.New(t.Context(), p, cfg)
	must(t, err)
	defer d.Stop()
	next(t, d)
	next(t, d)
	must(t, d.Prompt("p1", "review"))
	params := field(t, p.write(t, 3, "p1"), "params")
	wire := field(t, params, "outputSchema")
	assertClosed(t, wire, "findings", "needed", "reason", "status")
	props := field(t, wire, "properties")
	if !reflect.DeepEqual(field(t, props, "status")["enum"], []any{"done", "blocked"}) {
		t.Fatalf("lost status contract: %v", props)
	}
	reason := optionalNode(t, field(t, props, "reason"))
	if !reflect.DeepEqual(reason["enum"], []any{"old", "new"}) {
		t.Fatalf("lost reason enum: %v", reason)
	}
	items := field(t, optionalNode(t, field(t, props, "findings")), "items")
	assertClosed(t, items, "file", "line")
	feed(t, p, d, accepted)
	const answer = `{"status":"done","needed":null,"reason":null,"findings":[{"file":"x","line":null},{"file":"y","line":9007199254740993}]}`
	encoded, err := json.Marshal(answer)
	must(t, err)
	feed(t, p, d, strings.Replace(final, `"{\"status\":\"ok\"}"`, string(encoded), 1))
	end := event[session.TurnEnded](t, feed(t, p, d, completed))
	if string(
		end.StructuredOutput,
	) != `{"findings":[{"file":"x"},{"file":"y","line":9007199254740993}],"needed":null,"status":"done"}` {
		t.Fatalf("strict transport changed the step result: %s", end.StructuredOutput)
	}
}

func assertClosed(t *testing.T, schema map[string]any, names ...any) {
	t.Helper()
	if schema["additionalProperties"] != false || !reflect.DeepEqual(schema["required"], names) {
		t.Errorf("strict object requires all %v and no extras: %v", names, schema)
	}
}

func optionalNode(t *testing.T, schema map[string]any) map[string]any {
	t.Helper()
	branches, ok := schema["anyOf"].([]any)
	if !ok || len(branches) != 2 || !reflect.DeepEqual(branches[1], map[string]any{"type": "null"}) {
		t.Fatalf("optional field cannot be omitted via null: %v", schema)
	}
	value, ok := branches[0].(map[string]any)
	if !ok {
		t.Fatal(branches)
	}
	return value
}

func TestStrictStepDynamicRoot(t *testing.T) {
	t.Parallel()
	const schema = `{"type":"object","properties":{"status":{"type":"string"}},"required":["status"],"additionalProperties":{"type":"integer"}}`
	const answer = `{"result":"{\"status\":\"ok\",\"unexpected key\":9007199254740993}"}`
	wire, result := strictRoundTrip(t, schema, answer)
	assertClosed(t, wire, "result")
	if wire["type"] != "object" || field(t, field(t, wire, "properties"), "result")["type"] != "string" {
		t.Errorf("dynamic keys require a strict root object: %v", wire)
	}
	if result != `{"status":"ok","unexpected key":9007199254740993}` {
		t.Errorf("dynamic root was not restored: %s", result)
	}
}

func TestStrictStepNullableContainers(t *testing.T) {
	t.Parallel()
	const schema = `{"type":"object","properties":{"status":{"type":"string"},
		"values":{"type":["array","null"],"items":{"type":["object","null"],"properties":{"note":{"type":"string"}}}}},
		"required":["status","values"]}`
	wire, result := strictRoundTrip(t, schema, `{"status":"ok","values":[null,{"note":null},{"note":"yes"}]}`)
	values := field(t, field(t, wire, "properties"), "values")
	items := field(t, values, "items")
	assertClosed(t, items, "note")
	if !reflect.DeepEqual(values["type"], []any{"array", "null"}) ||
		!reflect.DeepEqual(items["type"], []any{"object", "null"}) {
		t.Errorf("lost a nullable type: %v", wire)
	}
	if result != `{"status":"ok","values":[null,{},{"note":"yes"}]}` {
		t.Errorf("nullable array or object was not restored: %s", result)
	}
}

func TestStrictStepMixedAndOpenValues(t *testing.T) {
	t.Parallel()
	const schema = `{"type":"object","properties":{"status":{"type":"string"},
		"mixed":{"type":["array","object","string"]},
		"open":{"type":"object","additionalProperties":true,"properties":{"name":{"type":"string"}}}},
		"required":["status","mixed","open"]}`
	wire, result := strictRoundTrip(t, schema, `{"status":"ok","mixed":"[1]","open":"{\"name\":\"key\",\"value\":42}"}`)
	for _, key := range []string{"mixed", "open"} {
		if prop := field(t, field(t, wire, "properties"), key); prop["type"] != "string" {
			t.Errorf("cannot represent %s as a strict value: %v", key, prop)
		}
	}
	if result != `{"mixed":[1],"open":{"name":"key","value":42},"status":"ok"}` {
		t.Errorf("mixed or open value was not restored: %s", result)
	}
}

func strictRoundTrip(t *testing.T, schema, answer string) (map[string]any, string) {
	t.Helper()
	cfg := config()
	cfg.Step, cfg.Schema = true, schema
	p := held(t, boot)
	d, err := codex.New(t.Context(), p, cfg)
	must(t, err)
	defer d.Stop()
	next(t, d)
	next(t, d)
	must(t, d.Prompt("p1", "measure"))
	wire := field(t, field(t, p.write(t, 3, "p1"), "params"), "outputSchema")
	feed(t, p, d, accepted)
	encoded, err := json.Marshal(answer)
	must(t, err)
	feed(t, p, d, strings.Replace(final, `"{\"status\":\"ok\"}"`, string(encoded), 1))
	end := event[session.TurnEnded](t, feed(t, p, d, completed))
	return wire, string(end.StructuredOutput)
}

func TestStrictStepFreeFormValues(t *testing.T) {
	t.Parallel()
	const original = `{"type":"object","properties":{"status":{"type":"string"},"values":{"type":"object","additionalProperties":{"type":"number"}}},"required":["status","values"]}`
	schema, result := strictRoundTrip(t, original, `{"status":"ok","values":"{\"foo\":2}"}`)
	values := field(t, field(t, schema, "properties"), "values")
	description, ok := values["description"].(string)
	if !ok || values["type"] != "string" || !strings.Contains(description, "additionalProperties") {
		t.Errorf("lost dynamic map contract: %v", values)
	}
	if result != `{"status":"ok","values":{"foo":2}}` {
		t.Fatalf("map was not restored: %s", result)
	}
}

func TestStrictStepDoesNotEraseDuplicateChoice(t *testing.T) {
	t.Parallel()
	const schema = `{"type":"object","required":["status","choices"],"properties":{
		"status":{"type":"string"},"choices":{"type":"array","items":{"type":"object",
		"required":["run"],"properties":{"run":{"type":"boolean"}}}}}}`
	const answer = `{"status":"ok","choices":[{"run":true,"run":false}]}`
	_, result := strictRoundTrip(t, schema, answer)
	if result != answer {
		t.Fatalf("the engine needs the duplicate field for a schema refusal, got %s", result)
	}
}
