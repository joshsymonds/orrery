package stepmcp

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// The JSON Schema key of a type, and the types of the objects and strings of a delivery request.
const (
	controlName     = "ControlRequest"
	observeField    = "observe"
	runCommandName  = "RunCommandRequest"
	rolloutField    = "rollout"
	audienceSource  = "source"
	requestField    = "request"
	resultField     = "result"
	draftRole       = "deliberation"
	journeysRole    = "journeys"
	revisionRole    = "revision"
	scopeRole       = "scope"
	arbitrationRole = "arbitration"
	askKey          = "ask"
	answerKey       = "answer"
	refKey          = "$ref"
	closureRole     = "closure"
	assessmentRole  = "assessment"
	materialityRole = "materiality"
	partField       = "part"
	reviewerRole    = "Reviewer"
	experimentRole  = "experiment"
	captureField    = "capture"
	verdictField    = "verdict"
	correctField    = "correct"
	enumKey         = "enum"
	actRequestName  = "ActRequest"
	operationField  = "operationId"
	decisionField   = "decision"
	findingField    = "finding"
	discoveryRole   = "discovery"
	detailField     = "detail"
	eventField      = "event"
	engineerRole    = "Engineer"
	typeKey         = "type"
	objectType      = "object"
	stringType      = "string"
	arrayType       = "array"
	itemsKey        = "items"
	shipperRole     = "Shipper"
	guidancePart    = "guidance"
	refreshField    = "refreshGuidance"
	reasonField     = "reason"
	directorRole    = "Director"
	claimField      = "claim"
	subjectField    = "subject"
	evidenceField   = "evidence"
	expectedField   = "expected"
	planField       = "plan"
	assureField     = "assure"
	audienceField   = "audience"
	transitionField = "transition"

	instructionField = "ownerInstruction"
	generationField  = "generation"
	designIDField    = "designId"
)

// deliveryRequired returns the fields each Delivery message must carry to mean anything, by message and JSON name. The
// controller judges the rest.
func deliveryRequired() map[protoreflect.Name][]string {
	const explanation = "explanation"
	return map[protoreflect.Name][]string{
		runCommandName:         {operationField},
		controlName:            {operationField, designIDField, generationField, "expectedVersion"},
		"SubmitDesignsRequest": {"designs"},
		"ProjectExcerpt":       {"path", "quote"},
		"DesignReviewRequest":  {"ownerWords"},
		"DesignSynthesis":      {"summary"},
		"DesignResolution":     {findingField, resultField},
		"DesignSubmission":     {operationField, designIDField, decisionField, instructionField},
		"Blueprint":            {"id", expectedField},
		actRequestName:         {operationField, designIDField, generationField},
		"InspectRequest":       {designIDField, partField},
		"Commission":           {"id"},
		"Delegate":             {"id", "title", "brief"},
		"Schedule":             {"cpus", "memoryMib"},
		"Submission":           {"id"},
		"Subject":              {"kind", "id"},
		"Evidence":             {"text"},
		"WaitRequest":          {eventField, detailField},
		"Signal":               {eventField},
		"Disposition":          {findingField, explanation},
		"Fulfillment":          {explanation},
		"Accounting":           {subjectField, explanation},
		"Assessment":           {"assignment", explanation},
		"Correction":           {"change", findingField},
		"Guidance":             {"change", detailField},
		"Confirmation":         {"observation", "explanation"},
		"RetryChecks":          {"candidates"},
		"Package":              {"digest", "size"},
		"ShippingRelation":     {reasonField},
		"RolloutDecision":      {reasonField},
		"GuidanceRefresh":      {reasonField},
		"GuideRequest":         {"repository"},
		"ReleasePlan":          {"outcome", "steps", "claims"},
		"PlanStep":             {"id", "action", "resources"},
		"ReleaseClaim":         {"id", expectedField},
		"ReleaseAssessment":    {claimField, "standing", explanation},
		"AudienceDecision":     {audienceSource, "members"},
		"AudienceMember":       {"target", "state"},
		"TransitionProposal":   {"id", reasonField, "changes", "deadlineSeconds"},
		"ProposedChange":       {"kind", "id", "action", "desired", "read"},
		"CommandUse":           {"binding"},
		"ProposedProbe":        {"name", "run"},
		"ProposedRecovery":     {"withinSeconds", "health"},
		"DiscoveryGrant": {
			"candidate",
			"risk",
		},
		"Claim":        {"failure", "anchor", "reproduce", "rating"},
		"ReviewRating": {"impact", "frequency", "reach", "persistence"},
		"ScopeReport":  {"concerns"},
		"ScopeConcern": {"subjects", "basis", "counterexample"},
		"Verdict":      {findingField, resultField, evidenceField},
	}
}

// deliveryNotes returns the descriptions of the fields whose names do not say enough, by message and field.
func deliveryNotes() map[protoreflect.FullName]string {
	const proposal = "vada.engine.v1.DesignSubmission."
	const query = "vada.engine.v1.GuideRequest."
	const audience = "vada.engine.v1.Audience"

	return map[protoreflect.FullName]string{
		proposal + "review":               "One parallel Discovery. ownerWords quotes only the original request and decisions verbatim, excluding review permission, proposed solutions and tests. Supply repository and exact base. Optional projectFacts quote relevant existing behavior from tracked paths. Exclude proposal, implementation, tests and other findings.",
		proposal + "synthesis":            "Resolve every Finding by ID. Use adopt with revised blueprint ID and acceptance, unacceptable or optional reuse guidance, or explain a different adoption. Use reject with reason, defer with boundary in explanation, or open. Give brief summary and extras for unrequested differences, especially manual work. Await deliberation again for both scope reports.",
		proposal + "retry_scope":          "Use DRAFT with retryScope:true and expectedDraft to retry interrupted scope Reviewers on the same draft.",
		proposal + "scope_resolution":     "If either report raises concerns, explain how you resolved them together under existing authority. Include this text with DRAFT to revise or with AGREE or START to adopt.",
		"vada.engine.v1.Verdict.expected": "Required for canonical correct verdicts only. State the short observable obligation. Omit for duplicates and other results.",
		proposal + "operation_id":         "Stable within the Design. Repeat unchanged to recover a receipt.",
		proposal + "owner_instruction":    "Full latest owner message verbatim. Reuse it through drafting, review and the agreement or START it explicitly authorizes.",
		proposal + "expected_generation":  "Current agreed generation, zero for a new Design.",
		proposal + "expected_draft":       "Current draft operation ID. Omit content to adopt this draft or the current agreement.",
		proposal + "repository":           "Use . for this conversation’s .vada.toml checkout or an absolute controller path. Supply the full base commit, intent and Blueprints.",
		query + "repository":              "Absolute Git checkout path on the controller.",
		query + "revision":                "What would ship, compared with the integration branch.",
		query + "proposal":                "Complete guide text. Returns a patch for somebody with write access.",
		proposal + "publication":          "State the owner’s exception or decision. Omit to keep an earlier decision, otherwise use the approved repository default or end at acceptance.",
		proposal + "audience":             "Who must receive the outcome, including exceptions. Use the owner's words. Omit to retain an agreed audience or use an approved default.",

		audience + "Decision.source":            "Membership basis or change",
		audience + "Decision.observed":          "Unix ms or now",
		audience + "Decision.owner_instruction": "Current owner message verbatim, to change a resolved audience",
		audience + "Member.destinations":        "Omit for target itself",
	}
}

// requestSchema returns the input schema of a tool whose arguments are message as protojson, read from its descriptor
// so that the two cannot differ. Every object is closed.
func requestSchema(message proto.Message, role string) (json.RawMessage, error) {
	delegated := role == "delivery"
	if delegated {
		role = shipperRole
	}
	schema, err := messageSchema(message.ProtoReflect().Descriptor(), role)
	if err != nil {
		return nil, err
	}
	// The actions repeat protocol messages and lists of strings. Point the
	// copies at one definition. The unrestricted schema has every action, so
	// one can define another's input. Role tables share only the inputs
	// present after filtering.
	if properties, ok := schema["properties"].(map[string]any); delegated && ok {
		for _, legacy := range []string{"publish", rolloutField, transitionField, planField, assureField} {
			delete(properties, legacy)
		}
	}
	switch message.(type) {
	case *v1.RunCommandRequest:
		// The command and its schedule repeat several lists of strings.
		shareDefinitions(schema, make(map[string]any), map[string]any{"s": listSchema()}, true)
	case *v1.ActRequest:
		defs := make(map[string]any)
		if role != shipperRole {
			defs["s"] = listSchema()
		}
		if role == "" {
			shareCopies(schema, false)
		} else if shareErr := shareRoleDefinitions(schema, defs, role); shareErr != nil {
			return nil, shareErr
		}
		if role != shipperRole {
			schema["$defs"] = defs
		}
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
		if hidden(message, field.JSONName(), role) {
			continue
		}
		property, err := fieldSchema(field)
		if err != nil {
			return nil, err
		}
		if note := notes[field.FullName()]; note != "" && (message.Name() != actRequestName || role != "") {
			property["description"] = note
		}
		if message.Name() == runCommandName && role == "" && field.JSONName() == "schedule" {
			property["required"] = []string{}
		}
		if message.Name() == "InspectRequest" && field.JSONName() == partField {
			property[enumKey] = inspectParts(role)
		}
		if message.Name() == actRequestName {
			actionInputs(property, field.JSONName(), role)
		}
		properties[field.JSONName()] = property
	}
	schema := map[string]any{
		typeKey: objectType, "properties": properties, "required": required, "additionalProperties": false,
	}
	if message.Name() == controlName {
		const actionAndOptions = 3 // One action plus ownerInstruction and preserveChecksFrom.
		schema["minProperties"], schema["maxProperties"] = len(required)+1, len(required)+actionAndOptions
	} else if message.Oneofs().Len() > 0 {
		schema["minProperties"], schema["maxProperties"] = len(required)+1, len(required)+1
	}
	return schema, nil
}

// Shared protocol messages also carry fields supplied by the controller
// or reserved for a different action.
func actionInputs(schema map[string]any, action, role string) {
	if action == askKey {
		schema["required"] = []string{eventField, detailField}
	}
	fields, ok := schema["properties"].(map[string]any)
	if !ok {
		return
	}
	switch action {
	case verdictField:
		verdictInputs(schema, fields, role)
	case askKey, answerKey:
		delete(fields, "change")
	case "relate":
		delete(fields, "id")
		delete(fields, "actor")
	case rolloutField:
		delete(fields, "candidate")
		if role == "" {
			// Only a Shipper answers a guarded transition, and its session names its role.
			for _, name := range guardedChoices() {
				delete(fields, name)
			}
		}
		if role != shipperRole {
			// Without a role hint the controller still judges the rollout as it is now.
			delete(fields, "incident")
		}
	case "wait":
		if role != shipperRole {
			delete(fields, "until")
		}
	case planField, assureField, audienceField:
		// The controller identifies what a role records.
		for _, name := range []string{"id", "actor", generationField, "recorded"} {
			delete(fields, name)
		}
	}
	if role != "" {
		roleInputs(fields, action, role)
	}
}

// guardedChoices are the fields of a rollout decision that answer a guarded transition.
func guardedChoices() []string { return []string{transitionField, "verify", "settled"} }

func roleInputs(fields map[string]any, action, role string) {
	switch action {
	case findingField:
		if role == draftRole || role == journeysRole {
			for _, name := range []string{subjectField, "observations", "blueprints", "artifacts"} {
				delete(fields, name)
			}
		}
	case audienceField:
		if role != directorRole {
			// Only a Director can carry the owner's change to a resolved audience.
			delete(fields, instructionField)
		}
	case askKey:
		delete(fields, "questionId")
	case discoveryRole:
		delete(fields, "groups")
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
		if field.FullName() == "vada.engine.v1.InspectRequest.part" {
			return map[string]any{enumKey: deliveryParts()}, nil
		}
		if field.FullName() == "vada.engine.v1.ReadDesignRequest.part" {
			return map[string]any{
				enumKey: append(designParts(), draftRole, "handoff", "environment", "attempt", "batch", "pressure"),
			}, nil
		}
		return map[string]any{typeKey: stringType}, nil
	case protoreflect.BoolKind:
		return map[string]any{typeKey: "boolean"}, nil
	case protoreflect.Int64Kind, protoreflect.Int32Kind, protoreflect.Uint32Kind:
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

func legacyReviewer(role string) bool { return role == reviewerRole || role == "Specialist" }

func reviewStage(role string) bool {
	switch role {
	case draftRole, journeysRole, revisionRole, scopeRole, arbitrationRole, experimentRole,
		assessmentRole,
		"mapping",
		discoveryRole,
		"verification",
		"convergence",
		materialityRole,
		closureRole,
		decisionField:
		return true
	}
	return false
}

func offered(role, name string) bool {
	if reviewStage(role) {
		return reviewField(role, name)
	}
	switch name {
	case "retryAttempt":
		return !legacyReviewer(role)
	case claimField, verdictField:
		return false
	case discoveryRole, "guide", "commission", "fulfill", "retain":
		return role == directorRole
	case "submit", "assess", "delegate":
		return role == engineerRole
	case "consult":
		return role == reviewerRole
	case "publish", rolloutField, requestField, refreshField, audienceField:
		return releaseField(role, name)
	case answerKey, "relate", "retryCheck", "retryReview", "retryChecks", "stopBatch":
		return role == engineerRole || role == directorRole
	case correctField:
		return role == directorRole || role == reviewerRole
	case "resolve":
		return role != "Implementer" && role != shipperRole && role != "Specialist"
	default:
		return true
	}
}

// hidden reports a retired field, one that has a tool of its own, and one that the role does not use. The table of a
// session without a role hint leaves out what only some roles decide, so that it stays small.
func hidden(message protoreflect.MessageDescriptor, field, role string) bool {
	switch message.Name() {
	case "DesignSynthesis":
		return field == closureRole
	case controlName, "ProjectRecipe":
		return !controlInput(string(message.Name()), field)
	case runCommandName:
		return !commandField(role, field)
	case "Schedule":
		return field == "reuse" // Only run_command's top-level opt-in is advertised.
	}
	switch field {
	case "expectations", "scopeReport":
		return role != scopeRole
	case "retryAttempt", audienceField:
		if message.Name() == actRequestName {
			return role == "" || !offered(role, field)
		}
	case captureField, "checks", "retryCheck", "retryChecks", guidancePart:
		return true
	case "confirm", planField, assureField, refreshField:
		return role != shipperRole
	case transitionField:
		// A rollout decision names one too.
		if message.Name() == actRequestName {
			return role != shipperRole
		}
	}
	return role != "" && !offered(role, field)
}

func releaseField(role, name string) bool {
	return role == shipperRole || role == engineerRole && name == requestField ||
		role == directorRole && name == audienceField
}

func reviewField(role, name string) bool {
	switch name {
	case "await":
		return role == experimentRole
	case findingField:
		return role == draftRole || role == journeysRole
	case operationField, generationField, designIDField, partField, "id", "cursor":
		return true
	case correctField:
		return role == decisionField || role == closureRole
	case claimField:
		return role == discoveryRole
	case verdictField:
		return role == materialityRole || role == assessmentRole || role == arbitrationRole ||
			role == "verification" || role == experimentRole || role == closureRole
	default:
		return false
	}
}

func listSchema() map[string]any {
	return map[string]any{typeKey: arrayType, itemsKey: map[string]any{typeKey: stringType}}
}

func shareRoleDefinitions(schema, defs map[string]any, role string) error {
	var err error
	repeated := map[string]any{"s": listSchema()}
	for name, m := range map[string]proto.Message{"use": &v1.CommandUse{}, "probe": &v1.ProposedProbe{}} {
		if repeated[name], err = messageSchema(m.ProtoReflect().Descriptor(), ""); err != nil {
			return err
		}
	}
	// The Shipper carries both publication and scheduling inputs. Named
	// anchors make references shorter than even a scalar schema.
	if role == shipperRole {
		repeated["i"] = map[string]any{typeKey: "integer"}
		repeated["b"] = map[string]any{typeKey: "boolean"}
		repeated["a"] = map[string]any{typeKey: stringType}
	}
	shareDefinitions(schema, defs, repeated, role == shipperRole)
	return nil
}

func sharedForm(key string, nested, repeated map[string]any) string {
	name := ""
	for form, one := range repeated {
		if reflect.DeepEqual(nested, one) {
			name = form
		}
	}
	switch {
	case name != "":
	case key == subjectField:
		name = key
	case key == observeField || key == findingField && nested["properties"] != nil:
		name = evidenceField
	}
	return name
}

// For the Shipper, anchor the first use in place to save a definition and
// a reference per shared input. Sort keys so the same fields always define
// the anchors. Other roles refer to separate definitions in $defs.
func shareDefinitions(schema, defs, repeated map[string]any, anchors bool) {
	for _, key := range slices.Sorted(maps.Keys(schema)) {
		nested, ok := schema[key].(map[string]any)
		if !ok {
			continue
		}
		// The Shipper's brief already explains the audience source and destinations.
		if anchors && (key == "destinations" || key == audienceSource) {
			delete(nested, "description")
		}
		name := definitionKey(sharedForm(key, nested, repeated))
		if anchors && name != "" && defs[name] != nil {
			schema[key] = map[string]any{refKey: "#" + name}
			continue
		}
		if name != "s" {
			shareDefinitions(nested, defs, repeated, anchors)
		}
		if name != "" {
			defs[name] = nested
			if anchors {
				nested["$anchor"] = name
			} else {
				schema[key] = map[string]any{refKey: "#/$defs/" + name}
			}
		}
	}
}

// shareCopies points repeated inputs at the action that defines them.
func shareCopies(schema map[string]any, inFinding bool) {
	for key, property := range schema {
		nested, ok := property.(map[string]any)
		if !ok {
			continue
		}
		if reflect.DeepEqual(nested, listSchema()) {
			schema[key] = map[string]any{refKey: "#/$defs/s"}
			continue
		}
		switch key {
		case findingField:
			shareCopies(nested, true)
		case answerKey:
			schema[key] = map[string]any{refKey: "#/properties/ask"}
		case observeField:
			schema[key] = map[string]any{refKey: "#/properties/finding"}
		case "accounted":
			nested[itemsKey] = map[string]any{refKey: "#/properties/retain"}
		case subjectField:
			if inFinding {
				continue
			}
			schema[key] = map[string]any{refKey: "#/properties/finding/properties/subject"}
		default:
			if fields, found := nested["properties"].(map[string]any); key == verdictField && found {
				fields["rating"] = map[string]any{refKey: "#/properties/claim/properties/rating"}
			}
			shareCopies(nested, inFinding)
		}
	}
}

func verdictInputs(schema, fields map[string]any, role string) {
	if role == materialityRole || role == assessmentRole {
		schema["required"] = []string{findingField, resultField, evidenceField, "rating"}
	} else {
		delete(fields, expectedField)
		if role == "" {
			return
		}
		delete(fields, "rating")
		delete(fields, "owned")
		delete(fields, "change")
	}
	if role != materialityRole {
		delete(fields, "sameAs")
	}
	if role == arbitrationRole {
		fields[resultField] = map[string]any{enumKey: []string{correctField, "dismiss", "gap"}}
	}
}

// Short, distinct names keep the references in the tool prompt small.
func definitionKey(name string) string {
	switch name {
	case subjectField:
		return "t"
	case evidenceField:
		return "e"
	case "probe":
		return "p"
	case "use":
		return "u"
	}
	return name
}
