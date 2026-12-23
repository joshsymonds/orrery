package stepmcp

import (
	"encoding/json"
	"fmt"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// The JSON Schema key of a type, and the types of the objects and strings of a delivery request.
const (
	typeKey    = "type"
	objectType = "object"
	stringType = "string"
)

// deliveryRequired returns the fields each Delivery message must carry to mean anything, by message and JSON name. The
// controller judges the rest.
func deliveryRequired() map[protoreflect.Name][]string {
	const explanation = "explanation"
	return map[protoreflect.Name][]string{
		"ActRequest":     {"operationId", "designId", "generation"},
		"InspectRequest": {"designId", "part"},
		"Commission":     {"id", "objective"},
		"Delegate":       {"id", "title", "brief"},
		"Submission":     {"id"},
		"Subject":        {"kind", "id"},
		"Evidence":       {"text"},
		"Signal":         {"event"},
		"Disposition":    {"finding", explanation},
		"Fulfillment":    {explanation},
		"Assessment":     {"assignment", explanation},
		"Correction":     {"change", "finding"},
		"Capture":        {"argv"},
	}
}

// deliveryNotes returns the descriptions of the fields whose names do not say enough, by message and field.
func deliveryNotes() map[protoreflect.FullName]string {
	const act, inspect = "orrery.engine.v1.ActRequest.", "orrery.engine.v1.InspectRequest."
	return map[protoreflect.FullName]string{
		act + "operation_id":      "New for each action. Repeat it only to repeat the identical call.",
		act + "generation":        "Agreement generation this was decided under",
		act + "commission":        "Commission a Change",
		act + "delegate":          "Give an Implementer an Assignment",
		act + "submit":            "Offer an assembled Candidate for Review",
		act + "observe":           "Record an Observation",
		act + "finding":           "Record a defect, conclusion or uncertainty",
		act + "note":              "Leave context for a successor",
		act + "wait":              "Name the event this work waits for",
		act + "ask":               "Ask the responsible party for a decision",
		act + "assess":            "Record the Engineer’s decision on returned work",
		act + "resolve":           "Dispose of a Finding",
		act + "fulfill":           "Record the Design as Delivered",
		act + "correct":           "Return a Finding to a Change's Engineer",
		act + "publish":           "Carry out an authorized publication",
		act + "capture":           "Run a command and keep its result as an Observation",
		act + "answer":            "Answer an ask",
		act + "consult":           "Ask a specialist to investigate this Candidate for the Reviewer",
		act + "acknowledge":       "Id of a notice you have read",
		inspect + "after_version": "Wait for a later committed version before reading",
	}
}

// requestSchema returns the input schema of a tool whose arguments are message as protojson, read from its descriptor
// so that the two cannot differ. Every object is closed.
func requestSchema(message proto.Message) (json.RawMessage, error) {
	schema, err := messageSchema(message.ProtoReflect().Descriptor())
	if err != nil {
		return nil, err
	}
	text, err := json.Marshal(schema)
	if err != nil {
		return nil, fmt.Errorf("encode input schema: %w", err)
	}
	return text, nil
}

// messageSchema returns the closed object schema of message. A message with a oneof takes its required fields and one
// choice, which it states as a count of properties, because the model providers refuse oneOf at the root of a tool's
// schema.
func messageSchema(message protoreflect.MessageDescriptor) (map[string]any, error) {
	required := deliveryRequired()[message.Name()]
	properties := make(map[string]any, message.Fields().Len())
	notes := deliveryNotes()
	for i := range message.Fields().Len() {
		field := message.Fields().Get(i)
		property, err := fieldSchema(field)
		if err != nil {
			return nil, err
		}
		if note := notes[field.FullName()]; note != "" {
			property["description"] = note
		}
		properties[field.JSONName()] = property
	}
	schema := map[string]any{
		typeKey: objectType, "properties": properties, "required": required, "additionalProperties": false,
	}
	if message.Oneofs().Len() > 0 {
		schema["minProperties"], schema["maxProperties"] = len(required)+1, len(required)+1
	}
	return schema, nil
}

// fieldSchema returns the schema of field as protojson writes it, an array of its values when it is repeated.
func fieldSchema(field protoreflect.FieldDescriptor) (map[string]any, error) {
	value, err := valueSchema(field)
	if err != nil || !field.IsList() {
		return value, err
	}
	return map[string]any{typeKey: "array", "items": value}, nil
}

// valueSchema returns the schema of one value of field. A kind no delivery tool takes is an error.
func valueSchema(field protoreflect.FieldDescriptor) (map[string]any, error) {
	if field.IsMap() {
		return nil, fmt.Errorf("input schema: %s is a map", field.FullName())
	}
	switch field.Kind() {
	case protoreflect.StringKind:
		if field.FullName() == "orrery.engine.v1.InspectRequest.part" {
			return map[string]any{typeKey: stringType, "enum": deliveryParts()}, nil
		}
		return map[string]any{typeKey: stringType}, nil
	case protoreflect.Int64Kind:
		return map[string]any{typeKey: "integer"}, nil
	case protoreflect.EnumKind:
		return map[string]any{typeKey: stringType, "enum": enumNames(field.Enum())}, nil
	case protoreflect.MessageKind:
		return messageSchema(field.Message())
	default:
		return nil, fmt.Errorf("input schema: %s is a %s", field.FullName(), field.Kind())
	}
}

// enumNames returns the names of enum's values but the unspecified one, which says nothing.
func enumNames(enum protoreflect.EnumDescriptor) []string {
	names := make([]string, 0, enum.Values().Len())
	for i := range enum.Values().Len() {
		if value := enum.Values().Get(i); value.Number() != 0 {
			names = append(names, string(value.Name()))
		}
	}
	return names
}

// choiceNames returns the JSON names of the fields in message's oneofs.
func choiceNames(message proto.Message) []string {
	var names []string
	oneofs := message.ProtoReflect().Descriptor().Oneofs()
	for i := range oneofs.Len() {
		for j := range oneofs.Get(i).Fields().Len() {
			names = append(names, oneofs.Get(i).Fields().Get(j).JSONName())
		}
	}
	return names
}
