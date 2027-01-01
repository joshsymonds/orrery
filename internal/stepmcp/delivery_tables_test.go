package stepmcp

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
)

// The expectations in this file are written by hand from what the controller lets each role do and what its brief names.
// They must not be derived from the functions that build the tables, which they check. A field added to a request fails
// here until this file says whose table offers it.

// roleTable is what one role's table must offer. The role "" is a session without a role hint.
type roleTable struct {
	actions string // The actions of delivery_act.
	reads   string // The inputs of delivery_inspect besides designId, part and id.
	parts   string // The parts of the record delivery_inspect names, in order.
	extras  string // The tools besides delivery_act and delivery_inspect.
}

func roleTables() map[string]roleTable {
	const (
		common  = "observe finding note wait ask acknowledge stopAttempt "
		reads   = "await cursor afterVersion"
		record  = "index agreement work observations findings history diff releases shipping guidance"
		staffed = record + " attempt batch environment"
		frozen  = "agreement diff source search files patch"
	)
	return map[string]roleTable{
		"": {
			actions: common + "commission delegate submit resolve fulfill correct publish answer assess consult " +
				"retain retryReview stopBatch guide claim verdict discovery relate request rollout",
			reads: reads,
			parts: record + " source search files patch attempt batch environment acceptance assurance pressure verification",
		},
		"Director": {
			actions: common + "retryAttempt commission resolve fulfill correct answer retain retryReview stopBatch guide " +
				"discovery relate audience",
			reads:  reads,
			parts:  staffed + " assurance deliberation",
			extras: "delivery_guide delivery_submit goal_control goal_get goal_list run_command step_start",
		},
		"Engineer": {
			extras:  "run_command",
			actions: common + "retryAttempt delegate submit resolve answer assess retryReview stopBatch relate request",
			reads:   reads,
			parts:   staffed + " acceptance pressure verification",
		},
		"delivery": {
			extras:  "run_command",
			actions: common + "retryAttempt request refreshGuidance audience confirm",
			reads:   reads,
			parts:   staffed + " acceptance assurance verification",
		},
		"Shipper": {
			extras:  "run_command",
			actions: common + "retryAttempt publish rollout request refreshGuidance plan assure audience transition confirm",
			reads:   reads,
			parts:   staffed + " acceptance assurance verification",
		},
		"Implementer": {extras: "run_command", actions: common + "retryAttempt", reads: reads, parts: staffed},
		"Reviewer": {
			actions: common + "resolve correct consult",
			reads:   reads,
			parts:   record + " source search files patch",
		},
		"Specialist":   {actions: common, reads: reads, parts: record + " source search files patch"},
		"deliberation": {actions: "finding", reads: "cursor", parts: "request source search"},
		"journeys":     {actions: "finding", reads: "cursor", parts: "request"},
		"revision":     {reads: "cursor", parts: "request source search"},
		"scope": {
			actions: "expectations scopeReport",
			reads:   "cursor",
			parts:   "comparison source search files patch",
		},
		"arbitration":  {actions: "verdict", reads: "cursor", parts: frozen},
		"discovery":    {actions: "claim", reads: "cursor", parts: frozen},
		"mapping":      {reads: "cursor", parts: frozen},
		"verification": {actions: "verdict", reads: "cursor", parts: frozen},
		"convergence":  {reads: "cursor", parts: frozen},
		"materiality":  {actions: "verdict", reads: "cursor", parts: frozen + " observations findings work"},
		"assessment":   {actions: "verdict", reads: "cursor", parts: frozen + " observations findings work"},
		"experiment": {
			extras:  "run_command",
			actions: "verdict",
			reads:   "await cursor",
			parts:   frozen + " observations attempt",
		},
		"closure":  {actions: "verdict correct", reads: "cursor", parts: frozen + " observations"},
		"decision": {actions: "correct", reads: "cursor", parts: frozen + " observations"},
	}
}

// withheld returns the fields below an action or a Design that role's table must not offer, by path. Everything else in
// a nested message must be offered.
func withheld(role string) map[string]string {
	fields := map[string]string{
		"delivery_act.relate":               "id actor",
		"delivery_act.rollout":              "candidate incident",
		"delivery_submit.designs":           "checks",
		"delivery_submit.designs.synthesis": "closure",
		"run_command":                       "directory designId generation release destination revision readback",
		"run_command.schedule":              "reuse",
		"delivery_act.ask":                  "questionId change",
		"delivery_act.answer":               "change",
		"delivery_act.discovery":            "groups",
		"delivery_act.verdict":              "rating change owned sameAs expected",
		"delivery_act.wait":                 "until",
	}
	switch role {
	case "":
		delete(fields, "delivery_act.discovery")
		fields["delivery_act.verdict"] = "expected"
		fields["delivery_act.ask"] = "change"
		fields["run_command"] = "readback"
		// A guarded transition is answered by a Shipper, whose session names its role.
		fields["delivery_act.rollout"] += " transition verify settled"
	case "deliberation", "journeys":
		fields["delivery_act.finding"] = "subject observations blueprints artifacts"
	case "Director":
		fields["run_command"] = "directory designId generation readback"
		fields["delivery_act.audience"] = "id actor generation recorded"
	case "Engineer":
		fields["run_command"] = "directory designId generation release destination readback"
	case "Shipper", "delivery":
		fields["run_command"] = "directory designId generation release destination revision"
		delete(fields, "delivery_act.wait")
		fields["delivery_act.rollout"] = "candidate"
		// Only a Director can carry the owner's change to a resolved audience.
		fields["delivery_act.audience"] = "id actor generation recorded ownerInstruction"
		// The controller identifies what a Shipper records.
		fields["delivery_act.plan"], fields["delivery_act.assure"] = "id actor recorded", "id actor recorded"
	case "experiment":
		fields["run_command"] += " schedule reuse"
	case "materiality":
		delete(fields, "delivery_act.verdict")
	case "assessment":
		fields["delivery_act.verdict"] = "sameAs"
	}
	if role != "" {
		fields["run_command"] += " ownerInstruction"
	}
	return fields
}

// retiredActions are fields of ActRequest that no table offers. Records made with them still decode.
const retiredActions = "retryCheck retryChecks capture"

// mustSupply returns the inputs a call must supply for the message at path.
func mustSupply(role, path string, message protoreflect.Name) string {
	switch {
	case path == "run_command.schedule" && role == "":
		return ""
	case path == "delivery_act.ask", path == "delivery_act.answer" && role == "":
		return "event detail"
	case path == "delivery_act.verdict" && (role == "materiality" || role == "assessment"):
		return "finding result evidence rating"
	}
	return map[protoreflect.Name]string{
		"ActRequest":           "operationId designId generation",
		"InspectRequest":       "designId part",
		"SubmitDesignsRequest": "designs",
		"ProjectExcerpt":       "path quote",
		"DesignReviewRequest":  "ownerWords",
		"DesignSynthesis":      "summary",
		"DesignResolution":     "finding result",
		"DesignSubmission":     "operationId designId decision ownerInstruction",
		"Blueprint":            "id expected",
		"Commission":           "id",
		"Delegate":             "id title brief",
		"Submission":           "id",
		"Package":              "digest size",
		"Subject":              "kind id",
		"Evidence":             "text",
		"WaitRequest":          "event detail",
		"Signal":               "event",
		"Disposition":          "finding explanation",
		"Fulfillment":          "explanation",
		"Accounting":           "subject explanation",
		"Assessment":           "assignment explanation",
		"Correction":           "change finding",
		"Guidance":             "change detail",
		"Schedule":             "cpus memoryMib",
		"RunCommandRequest":    "operationId",
		"Confirmation":         "observation explanation",
		"ShippingRelation":     "reason",
		"RolloutDecision":      "reason",
		"GuidanceRefresh":      "reason",
		"AudienceDecision":     "source members",
		"AudienceMember":       "target state",
		"TransitionProposal":   "id reason changes deadlineSeconds",
		"ProposedChange":       "kind id action desired read",
		"CommandUse":           "binding",
		"ProposedProbe":        "name run",
		"ProposedRecovery":     "withinSeconds health",
		"ReleasePlan":          "outcome steps claims",
		"PlanStep":             "id action resources",
		"ReleaseClaim":         "id expected",
		"ReleaseAssessment":    "claim standing explanation",
		"GuideRequest":         "repository",
		"DiscoveryGrant":       "candidate risk",
		"Claim":                "failure anchor reproduce rating",
		"ReviewRating":         "impact frequency reach persistence",
		"ScopeReport":          "concerns",
		"ScopeConcern":         "subjects basis counterexample",
		"Verdict":              "finding result evidence",
	}[message]
}

// tableProblems compares a resolved input schema with its message and the expectations of role, at every depth.
func tableProblems(role, tool string, schema map[string]any, message protoreflect.MessageDescriptor) []string {
	var problems []string
	report := func(path, format string, args ...any) {
		problems = append(problems, path+": "+fmt.Sprintf(format, args...))
	}
	hidden := withheld(role)
	var object func(string, map[string]any, protoreflect.MessageDescriptor)
	var value func(string, map[string]any, protoreflect.FieldDescriptor)
	object = func(path string, schema map[string]any, message protoreflect.MessageDescriptor) {
		known := []string{"type", "properties", "required", "additionalProperties", "description"}
		if message.Oneofs().Len() > 0 {
			known = append(known, "minProperties", "maxProperties", "$defs")
			if schema["minProperties"] != 4.0 || schema["maxProperties"] != 4.0 {
				report(path, "does not take its three required inputs and one action")
			}
		}
		if schema["type"] != "object" || schema["additionalProperties"] != false {
			report(path, "is not a closed object")
		}
		for key := range schema {
			if !slices.Contains(known, key) {
				report(path, "states %s", key)
			}
		}
		want := map[string]protoreflect.FieldDescriptor{}
		skip := strings.Fields(hidden[path])
		for i := range message.Fields().Len() {
			field := message.Fields().Get(i)
			want[field.JSONName()] = field
		}
		for _, name := range skip {
			if want[name] == nil {
				report(path, "withholds %s, which %s does not have", name, message.Name())
			}
			delete(want, name)
		}
		switch message.Name() {
		case "ActRequest":
			keep(want, "operationId designId generation "+roleTables()[role].actions, func(name string) {
				report(path, "%s is no field of it", name)
			})
		case "InspectRequest":
			keep(want, "designId part id "+roleTables()[role].reads, func(name string) {
				report(path, "%s is no field of it", name)
			})
		}
		properties, _ := schema["properties"].(map[string]any)
		for name := range properties {
			if want[name] == nil {
				report(path, "offers %s", name)
			}
		}
		got := slices.Sorted(slices.Values(texts(schema["required"])))
		need := sortedFields(mustSupply(role, path, message.Name()))
		if len(need) == 0 && (path != "run_command.schedule" || role != "") || !slices.Equal(got, need) {
			report(path, "requires %v, want %v", got, need)
		}
		for name, field := range want {
			property, ok := properties[name].(map[string]any)
			if !ok {
				report(path, "omits %s", name)
				continue
			}
			value(path+"."+name, property, field)
		}
	}
	value = func(path string, schema map[string]any, field protoreflect.FieldDescriptor) {
		if field.IsList() {
			items, ok := schema["items"].(map[string]any)
			if schema["type"] != "array" || !ok {
				report(path, "is not an array")
				return
			}
			schema = items
		}
		var choices []string
		kind := ""
		switch {
		case field.Kind() == protoreflect.MessageKind:
			object(path, schema, field.Message())
			return
		case field.FullName() == "vada.engine.v1.InspectRequest.part":
			choices = strings.Fields(roleTables()[role].parts)
		case role == "arbitration" && path == "delivery_act.verdict.result":
			choices = []string{"correct", "dismiss", "gap"}
		case field.Kind() == protoreflect.EnumKind:
			for i := range field.Enum().Values().Len() {
				if option := field.Enum().Values().Get(i); option.Number() != 0 {
					choices = append(choices, string(option.Name()))
				}
			}
		case field.Kind() == protoreflect.StringKind:
			kind = "string"
		case field.Kind() == protoreflect.BoolKind:
			kind = "boolean"
		default:
			kind = "integer"
		}
		if choices != nil {
			got := texts(schema["enum"])
			if !slices.Equal(got, choices) {
				report(path, "admits %v, want %v", got, choices)
			}
			return
		}
		if schema["type"] != kind || schema["enum"] != nil {
			report(path, "is %v, want any %s", schema["type"], kind)
		}
	}
	object(tool, schema, message)
	return problems
}

// texts returns the entries of a decoded JSON list as text.
func texts(list any) []string {
	entries, _ := list.([]any)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, fmt.Sprint(entry))
	}
	return names
}

// keep leaves only the named fields in want, and calls missing with each name it does not hold.
func keep(want map[string]protoreflect.FieldDescriptor, names string, missing func(string)) {
	list := strings.Fields(names)
	for _, name := range list {
		if want[name] == nil {
			missing(name)
		}
	}
	maps.DeleteFunc(
		want,
		func(name string, _ protoreflect.FieldDescriptor) bool { return !slices.Contains(list, name) },
	)
}

func sortedFields(names string) []string { return slices.Sorted(slices.Values(strings.Fields(names))) }

// servedTable returns the table a commissioned session of role gets, with every client Vada gives it.
func servedTable(t *testing.T, role string) *Table {
	t.Helper()
	table, err := NewDeliveryTable(unusedDelivery{}, WithDeliveryRole(role),
		WithCommands(struct{ enginev1connect.CommandsClient }{}),
		WithDesigns(struct{ enginev1connect.DesignsClient }{}),
		WithInvestigations(struct{ enginev1connect.StepsClient }{}),
		WithGoals(struct{ enginev1connect.GoalsClient }{}))
	if err != nil {
		t.Fatalf("the table of %q: %v", role, err)
	}
	return table
}

func resolvedSchema(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("decode input schema: %v", err)
	}
	// Translate named anchors to pointers for the shared test resolver.
	defs, _ := schema["$defs"].(map[string]any)
	for name, def := range defs {
		if _, ok := def.(map[string]any); !ok {
			t.Fatalf("invalid definition %s", name)
		}
	}
	translateAnchors(schema, schema, "#")
	resolveLocalSchemas(t, schema, schema)
	return schema
}

func translateAnchors(root, schema map[string]any, path string) {
	if anchor, ok := schema["$anchor"].(string); ok {
		delete(schema, "$anchor")
		replaceAnchor(root, "#"+anchor, path)
	}
	for key, value := range schema {
		if child, ok := value.(map[string]any); ok {
			translateAnchors(root, child, path+"/"+key)
		}
	}
}

func replaceAnchor(schema map[string]any, anchor, pointer string) {
	if schema["$ref"] == anchor {
		schema["$ref"] = pointer
	}
	for _, value := range schema {
		if child, ok := value.(map[string]any); ok {
			replaceAnchor(child, anchor, pointer)
		}
	}
}

func TestShipperScheduleDevices(t *testing.T) {
	t.Parallel()
	for _, tool := range servedTable(t, "Shipper").Tools() {
		if tool.Name != "run_command" {
			continue
		}
		var schema jsonschema.Schema
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Fatal(err)
		}
		resolved, err := schema.Resolve(nil)
		if err != nil {
			t.Fatal(err)
		}
		schedule := map[string]any{"cpus": 1, "memoryMib": 512, "devices": []any{"gpu"}}
		request := map[string]any{
			"operationId": "op", "argv": []any{"./check"}, "schedule": schedule, "reuse": true,
		}
		if err := resolved.Validate(request); err != nil {
			t.Fatal(err)
		}
		schedule["devices"] = []any{42}
		if resolved.Validate(request) == nil {
			t.Fatal("accepted a non-string device")
		}
		return
	}
	t.Fatal("missing run_command")
}

func deliveryRequests() map[string]proto.Message {
	return map[string]proto.Message{
		"delivery_act":     &v1.ActRequest{},
		"run_command":      &v1.RunCommandRequest{},
		"delivery_inspect": &v1.InspectRequest{},
		"delivery_submit":  &v1.SubmitDesignsRequest{},
		"delivery_guide":   &v1.GuideRequest{},
	}
}

// TestDeliveryTablesOfferEachRoleItsInputs checks every input of every delivery request on the table of every role: it is
// there or it is withheld on purpose, and each object is closed, with its own required inputs and choices.
func TestDeliveryTablesOfferEachRoleItsInputs(t *testing.T) {
	t.Parallel()
	offeredSomewhere := strings.Fields("operationId designId generation " + retiredActions)
	for role, want := range roleTables() {
		offeredSomewhere = append(offeredSomewhere, strings.Fields(want.actions)...)
		var names []string
		for _, tool := range servedTable(t, role).Tools() {
			names = append(names, tool.Name)
			request, ok := deliveryRequests()[tool.Name]
			if !ok {
				continue
			}
			for _, problem := range tableProblems(role, tool.Name, resolvedSchema(t, tool.InputSchema),
				request.ProtoReflect().Descriptor()) {
				t.Errorf("role %q: %s", role, problem)
			}
		}
		slices.Sort(names)
		if tools := sortedFields("delivery_act delivery_inspect " + want.extras); !slices.Equal(names, tools) {
			t.Errorf("role %q is served %v, want %v", role, names, tools)
		}
	}
	fields := (&v1.ActRequest{}).ProtoReflect().Descriptor().Fields()
	for i := range fields.Len() {
		if name := fields.Get(i).JSONName(); !slices.Contains(offeredSomewhere, name) {
			t.Errorf("no role is expected to have %s, and it is not listed as retired", name)
		}
	}
}

// TestDeliveryTableCheckCatchesMistakes breaks the Shipper's table one way at a time, so a check that no longer looks is
// noticed.
func TestDeliveryTableCheckCatchesMistakes(t *testing.T) {
	t.Parallel()
	const drop = "drop"
	for name, tc := range map[string]struct {
		at    string // The keys that lead to the object to break.
		key   string
		value any
		want  string
	}{
		"nothing":           {"properties note", "type", "string", ""},
		"missing action":    {"properties", "publish", drop, "omits publish"},
		"exposed action":    {"properties", "commission", map[string]any{}, "offers commission"},
		"missing nested":    {"properties rollout properties", "rollback", drop, "omits rollback"},
		"missing steps":     {"properties plan properties", "steps", drop, "omits steps"},
		"exposed nested":    {"properties rollout properties", "candidate", map[string]any{}, "offers candidate"},
		"open nested":       {"properties observe properties subject", "additionalProperties", drop, "not a closed object"},
		"optional input":    {"properties plan", "required", drop, "requires []"},
		"unspecified kind":  {"properties finding properties subject properties kind", "enum", []any{}, "admits []"},
		"loose list":        {"properties rollout properties rollback", "type", "string", "not an array"},
		"wrong type":        {"properties note", "type", "integer", "delivery_act.note: is integer, want any string"},
		"several actions":   {"", "maxProperties", 5.0, "one action"},
		"refused at a root": {"", "oneOf", []any{}, "states oneOf"},
	} {
		for _, tool := range servedTable(t, "Shipper").Tools() {
			if tool.Name != "delivery_act" {
				continue
			}
			schema := resolvedSchema(t, tool.InputSchema)
			object := schema
			for _, key := range strings.Fields(tc.at) {
				next, ok := object[key].(map[string]any)
				if !ok {
					t.Fatalf("%s: the schema has no %s in %s", name, key, tc.at)
				}
				// Resolved references share maps. Copy the path so only this occurrence changes.
				next = maps.Clone(next)
				object[key] = next
				object = next
			}
			if object[tc.key] = tc.value; tc.value == drop {
				delete(object, tc.key)
			}
			got := tableProblems("Shipper", tool.Name, schema, (&v1.ActRequest{}).ProtoReflect().Descriptor())
			if tc.want == "" && len(got) == 0 {
				continue
			}
			if tc.want == "" || len(got) != 1 || !strings.Contains(got[0], tc.want) {
				t.Errorf("%s: found %q, want %q", name, got, tc.want)
			}
		}
	}
}

// TestDeliveryRoleTablesStaySmall holds what every role is sent for commands, actions, reads and instructions
// to the limits of TestDeliveryPromptStaysSmall. The Director's further tools are measured apart.
func TestDeliveryRoleTablesStaySmall(t *testing.T) {
	t.Parallel()
	const instructionsMax, toolsMax = 1000, 6000
	for _, role := range slices.Sorted(maps.Keys(roleTables())) {
		table := servedTable(t, role)
		instructions, names := servedToolsAndInstructions(t, table.StepServer())
		commands := slices.Contains(strings.Fields(roleTables()[role].extras), "run_command")
		if slices.Contains(names, "run_command") != commands ||
			strings.Contains(instructions, "run_command") != commands {
			t.Errorf("role %q: command visibility or guidance disagrees with role", role)
		}
		total, command, extras := 0, 0, 0
		for _, tool := range table.Tools() {
			size := len(tool.Name) + len(tool.Description) + len(tool.InputSchema)
			switch tool.Name {
			case "delivery_act", "delivery_inspect":
				total += size
			case "run_command":
				command += size
			default:
				extras += size
			}
		}
		// Keep the existing action, read and instruction limits. The new command tool
		// must fit in their remaining space, including on the Shipper's table.
		if size := total + command + len(instructions); size > toolsMax+instructionsMax {
			t.Errorf("role %q: %d bytes including run_command, want at most %d", role, size, toolsMax+instructionsMax)
		}
		t.Logf(
			"role %q: %d bytes of tools including %d for run_command, %d of instructions, %d of further tools",
			role,
			total+command,
			command,
			len(instructions),
			extras,
		)
		if total > toolsMax || len(instructions) > instructionsMax || extras > 0 && role != "Director" {
			t.Errorf(
				"role %q is sent %d bytes of tools, %d of instructions and %d of further tools, want at most %d, %d "+
					"and none",
				role,
				total,
				len(instructions),
				extras,
				toolsMax,
				instructionsMax,
			)
		}
	}
}

func TestConversationRunCommandSchema(t *testing.T) {
	t.Parallel()
	table, err := NewTable(nil, WithCommands(struct{ enginev1connect.CommandsClient }{}))
	if err != nil {
		t.Fatal(err)
	}
	tool, ok := table.Lookup("run_command")
	if !ok || tool.Step {
		t.Fatal("expected run_command only in the conversation")
	}
	for _, problem := range tableProblems("", tool.Name, resolvedSchema(t, tool.InputSchema),
		(&v1.RunCommandRequest{}).ProtoReflect().Descriptor()) {
		t.Error(problem)
	}
	for _, phrase := range []string{"run_command", "schedule", "reuse", "designId", "generation"} {
		if !strings.Contains(table.instructions, phrase) {
			t.Errorf("conversation guidance omits %s", phrase)
		}
	}
}
