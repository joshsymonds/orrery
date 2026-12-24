package stepmcp

import (
	"encoding/json"
	"fmt"
	"reflect"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// The JSON Schema key of a type, and the types of the objects and strings of a delivery request.
const (
	enumKey        = "enum"
	actRequestName = "ActRequest"
	operationField = "operationId"
	decisionField  = "decision"
	findingField   = "finding"
	discoveryRole  = "discovery"
	eventField     = "event"
	engineerRole   = "Engineer"
	typeKey        = "type"
	objectType     = "object"
	stringType     = "string"
	arrayType      = "array"
	itemsKey       = "items"
	referenceKey   = "$ref"
	shipperRole    = "Shipper"
)

// deliveryRequired returns the fields each Delivery message must carry to mean anything, by message and JSON name. The
// controller judges the rest.
func deliveryRequired() map[protoreflect.Name][]string {
	const designID = "designId"
	const explanation = "explanation"
	return map[protoreflect.Name][]string{
		"SubmitDesignsRequest": {"designs"},
		"DesignSubmission":     {operationField, designID, decisionField, "ownerInstruction"},
		"Blueprint":            {"id", "expected"},
		actRequestName:         {operationField, designID, "generation"},
		"InspectRequest":       {designID, "part"},
		"Commission":           {"id"},
		"Delegate":             {"id", "title", "brief"},
		"Submission":           {"id"},
		"Subject":              {"kind", "id"},
		"Evidence":             {"text"},
		"WaitRequest":          {eventField, "detail"},
		"Signal":               {eventField},
		"Disposition":          {findingField, explanation},
		"Fulfillment":          {explanation},
		"Accounting":           {"subject", explanation},
		"Assessment":           {"assignment", explanation},
		"Correction":           {"change", findingField},
		"Capture":              {"argv"},
		"RetryChecks":          {"candidates"},
		"Package":              {"digest", "size"},
		"ShippingRelation":     {"kind", "change", "withDesign", "withChange", "reason"},
		"RolloutDecision":      {"reason"},
		"DiscoveryGrant": {
			"candidate",
			"risk",
		},
		"Claim":   {"failure", "anchor", "reproduce"},
		"Verdict": {findingField, "result", "evidence"},
	}
}

// deliveryNotes returns the descriptions of the fields whose names do not say enough, by message and field.
func deliveryNotes() map[protoreflect.FullName]string {
	const proposal = "orrery.engine.v1.DesignSubmission."

	return map[protoreflect.FullName]string{
		proposal + "operation_id":        "Stable within the Design. Repeat unchanged to recover a receipt.",
		proposal + "owner_instruction":   "Full latest owner message verbatim. One decision per Design per message.",
		proposal + "expected_generation": "Current agreed generation, zero for a new Design.",
		proposal + "expected_draft":      "Current draft operation ID. Omit content to adopt this draft or the current agreement.",
		proposal + "repository":          "Absolute Git checkout path on the controller. Supply with full base commit, intent and Blueprints for new content.",
	}
}

// requestSchema returns the input schema of a tool whose arguments are message as protojson, read from its descriptor
// so that the two cannot differ. Every object is closed.
func requestSchema(message proto.Message, role string) (json.RawMessage, error) {
	schema, err := messageSchema(message.ProtoReflect().Descriptor(), role)
	if err != nil {
		return nil, err
	}
	// The unrestricted schema repeats the Subject, the Evidence and lists of
	// strings. Point the copies at one definition. Role-specific schemas stand
	// alone, because the action that holds a definition can be absent.
	if _, ok := message.(*v1.ActRequest); ok && role == "" {
		shareCopies(schema)
		schema["$defs"] = map[string]any{"s": listSchema()}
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
func messageSchema(message protoreflect.MessageDescriptor, role string) (map[string]any, error) {
	required := deliveryRequired()[message.Name()]
	properties := make(map[string]any, message.Fields().Len())
	notes := deliveryNotes()
	for i := range message.Fields().Len() {
		field := message.Fields().Get(i)
		if role != "" && !offered(role, field.JSONName()) {
			continue
		}
		property, err := fieldSchema(field)
		if err != nil {
			return nil, err
		}
		if note := notes[field.FullName()]; note != "" && (message.Name() != actRequestName || role != "") {
			property["description"] = note
		}
		if message.Name() == actRequestName {
			actionInputs(property, field.JSONName(), role)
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

// Shared protocol messages also carry fields supplied by the controller
// or reserved for a different action.
func actionInputs(schema map[string]any, action, role string) {
	if action == "ask" {
		schema["required"] = []string{eventField, "detail"}
	}
	if role == "" {
		return
	}
	fields, ok := schema["properties"].(map[string]any)
	if !ok {
		return
	}
	switch action {
	case "ask":
		delete(fields, "questionId")
		delete(fields, "change")
	case "answer":
		delete(fields, "change")
	case "relate":
		delete(fields, "id")
		delete(fields, "actor")
	case "rollout":
		delete(fields, "candidate")
	case "capture":
		if role != "Director" {
			delete(fields, "destination")
			delete(fields, "release")
		}
		if role != engineerRole {
			delete(fields, "revision")
		}
	}
}

// fieldSchema returns the schema of field as protojson writes it, an array of its values when it is repeated.
func fieldSchema(field protoreflect.FieldDescriptor) (map[string]any, error) {
	value, err := valueSchema(field)
	if err != nil || !field.IsList() {
		return value, err
	}
	return map[string]any{typeKey: arrayType, itemsKey: value}, nil
}

// valueSchema returns the schema of one value of field. A kind no delivery tool takes is an error.
func valueSchema(field protoreflect.FieldDescriptor) (map[string]any, error) {
	if field.IsMap() {
		return nil, fmt.Errorf("input schema: %s is a map", field.FullName())
	}
	switch field.Kind() {
	case protoreflect.StringKind:
		if field.FullName() == "orrery.engine.v1.InspectRequest.part" {
			return map[string]any{enumKey: deliveryParts()}, nil
		}
		if field.FullName() == "orrery.engine.v1.ReadDesignRequest.part" {
			return map[string]any{enumKey: designParts()}, nil
		}
		return map[string]any{typeKey: stringType}, nil
	case protoreflect.BoolKind:
		return map[string]any{typeKey: "boolean"}, nil
	case protoreflect.Int64Kind:
		return map[string]any{typeKey: "integer"}, nil
	case protoreflect.EnumKind:
		return map[string]any{enumKey: enumNames(field.Enum())}, nil
	case protoreflect.MessageKind:
		return messageSchema(field.Message(), "")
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

// WithDeliveryRole narrows the displayed choices. The controller checks every request.
func WithDeliveryRole(role string) Option {
	return func(opts *serverOptions) { opts.deliveryRole = role }
}

func offered(role, name string) bool {
	const director = "Director"
	switch role {
	case discoveryRole, "verification", "materiality", "closure", decisionField:
		return reviewField(role, name)
	}
	switch name {
	case "claim", "verdict":
		return false
	case discoveryRole, "commission", "fulfill", "retain":
		return role == director
	case "submit", "assess", "delegate":
		return role == engineerRole
	case "consult":
		return role == "Reviewer"
	case "publish", "rollout", "request":
		return releaseField(role, name)
	case "answer", "relate", "retryCheck", "retryReview", "retryChecks", "stopBatch":
		return role == engineerRole || role == director
	case "correct":
		return role == director || role == "Reviewer"
	case "resolve":
		return role != "Implementer" && role != shipperRole && role != "Specialist"
	default:
		return true
	}
}

func releaseField(role, name string) bool {
	return role == shipperRole || role == engineerRole && name == "request"
}

func reviewField(role, name string) bool {
	switch name {
	case operationField, "generation", "designId", "part", "id", "capture", "await", "cursor":
		return true
	case "correct":
		return role == decisionField
	case "claim":
		return role == discoveryRole
	case "verdict":
		return role != discoveryRole && role != decisionField
	default:
		return false
	}
}

func listSchema() map[string]any {
	return map[string]any{typeKey: arrayType, itemsKey: map[string]any{typeKey: stringType}}
}

func shareCopies(schema map[string]any) {
	for key, property := range schema {
		nested, ok := property.(map[string]any)
		if !ok {
			continue
		}
		if reflect.DeepEqual(nested, listSchema()) {
			schema[key] = map[string]any{referenceKey: "#/$defs/s"}
			continue
		}
		if key == findingField {
			// Its Subject is the one the others point at.
			continue
		}
		if key == "observe" {
			schema[key] = map[string]any{referenceKey: "#/properties/finding"}
			continue
		}
		if key == "subject" {
			schema[key] = map[string]any{referenceKey: "#/properties/finding/properties/subject"}
			continue
		}
		shareCopies(nested)
	}
}
