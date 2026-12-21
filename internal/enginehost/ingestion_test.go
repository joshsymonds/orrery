package enginehost

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/grants"
)

func TestOfferedSchemaClosesUpkeepAndPreservesIDs(t *testing.T) {
	t.Parallel()
	schema := `{"type":"object","additionalProperties":false,"required":["status","id"],
		"properties":{"status":{"type":"string"},"id":{"type":"integer","enum":[9007199254740993]}}}`
	for _, original := range []string{schema, memberSchema((&memberLab{}).MemberOffers()), gates.VerdictSchema} {
		offered, err := offeredSchema(original, "change", true)
		if err != nil {
			t.Fatal(err)
		}
		if original == schema && !strings.Contains(offered, "9007199254740993") {
			t.Error("upkeep changed the allowed numeric ID")
		}
		root, err := schemaCompile(offered)
		if err != nil {
			t.Fatal(err)
		}
		upkeep, _ := schemaProperty(root, upkeepKey)
		items, _ := upkeep["items"].(map[string]any)
		if items["additionalProperties"] != false {
			t.Error("open upkeep items disqualify the step from strict structured output")
		}
	}
	if err := validateReturn(schema, []byte(`{"status":"done","id":9007199254740992}`)); err == nil ||
		!strings.Contains(err.Error(), "$.id") {
		t.Errorf("adjacent unoffered ID passed the enum check: %v", err)
	}
}

func TestStepReturnRejectsAmbiguousValues(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"1.0", "1e0", "9007199254740992.1", "9223372036854775808"} {
		raw := strings.Replace(memberWait, "[1]", "["+bad+"]", 1)
		err := validateReturn(memberSchema((&memberLab{}).MemberOffers()), []byte(raw))
		if err == nil || !strings.Contains(err.Error(), "$.decisions[0].rows[0]") {
			t.Errorf("row %s cannot decode as an integer, got %v", bad, err)
		}
	}
	raw := strings.Replace(memberWait, `"seconds":42`, `"place":1,"place":0,"seconds":42`, 1)
	if err := validateReturn(
		memberSchema((&memberLab{}).MemberOffers()),
		[]byte(raw),
	); err == nil ||
		!strings.Contains(err.Error(), "place") {
		t.Errorf("duplicate placement did not name the field: %v", err)
	}
	if err := validateReturn(memberSchema((&memberLab{}).MemberOffers()), []byte(memberWait+" {}")); err == nil {
		t.Error("accepted trailing data")
	}
}

func TestWardenOffersOnlyAvailableMemberChoices(t *testing.T) {
	t.Parallel()
	offers := (&memberLab{}).MemberOffers()
	var start StepStart
	check := func(choice string, want bool) {
		t.Helper()
		if err := memberStep(&start, FleetWardenPromptInput{Members: offers}); err != nil {
			t.Fatal(err)
		}
		raw := strings.Replace(memberWait, `"wait"`, schemaJSON(choice), 1)
		if err := validateReturn(start.Schema, []byte(raw)); (err == nil) != want {
			t.Errorf("availability of %s should be %t, got %v", choice, want, err)
		}
	}
	check("local_series", false)
	check("after_release", false)
	check("local_fast", true)
	offers[0].Places[0].AfterGrant = "grant"
	check("after_release", true)
	offers[0].Places[0].Runner = "remote"
	check("local_required", false)
	check("approve", true)
	offers[0].Places = nil
	check("pack", false)
	check("approve", false)
	check("wait", true)
	check("deny", true)
}

func TestWardenRefusesContradictoryNotices(t *testing.T) {
	t.Parallel()
	host := wardenReturnCheck(grants.Board{}, grants.WardenWake{}, nil, nil)
	fleet := fleetReturnCheck(grants.FleetBoard{})
	for _, failures := range [][]string{
		host(t.Context(), []byte(`{"status":"done","choice":"tell","reason":"hot","cause":"load","words":"busy","cleared":true}`)),
		fleet(t.Context(), []byte(`{"status":"done","choice":"tell","reason":"hot","cause":"load","tell":"busy","nextLook":30,"cleared":true}`)),
	} {
		if !strings.Contains(strings.Join(failures, " "), "cleared") {
			t.Errorf("expected a correction for cleared with tell, got %v", failures)
		}
	}
}

func TestFleetDetailSchemaNamesReadableSections(t *testing.T) {
	t.Parallel()
	schema := fleetPin{}.schema()
	check := func(section string) error {
		raw := `{"status":"done","snapshot":{"id":"pin","generation":1,"factsVersion":"one"},"actions":[],"ack":[],
			"detail":{"section":` + schemaJSON(section) + `,"index":0}}`
		return validateReturn(schema, []byte(raw))
	}
	if err := check("unknown"); err == nil || !strings.Contains(err.Error(), "$.detail.section") {
		t.Errorf("unknown section passed the schema: %v", err)
	}
	for _, section := range (&fleetView{}).sections() {
		if err := check(section.name); err != nil {
			t.Error(err)
		}
	}
	if err := check("guidance"); err != nil {
		t.Error(err)
	}
}

// Like the planner, keep optional properties last in each caller object.
// The schema stored on the step is not the schema the provider sees.
func TestOfferedSchemaKeepsCallerPropertyOrder(t *testing.T) {
	t.Parallel()
	const schema = `{"type":"object","properties":{"status":{"type":"string"},
		"tasks":{"type":"array","items":{"type":"object","properties":{
			"title":{"type":"string"},"kind":{"type":"string"}},"required":["title"]}},
		"verification":{"type":"string"},"unresolvable":{"type":"string"}},
		"required":["status","tasks","verification"]}`
	raw, err := offeredSchema(schema, "change", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, fields := range []string{
		`"title":{"type":"string"},"kind":`,
		`"verification":{"type":"string"},"unresolvable":`,
	} {
		if !strings.Contains(raw, fields) {
			t.Errorf("lost caller order %s in %s", fields, raw)
		}
	}
}

func TestModelSchemaComparesNumbersExactly(t *testing.T) {
	t.Parallel()
	const schema = `{"type":"object","properties":{"status":{"type":"string"},
		"rate":{"type":"number","enum":[1.25]},"ref":{"enum":[{"id":9007199254740993}]}}}`
	if err := validateReturn(
		schema,
		[]byte(`{"status":"done","rate":125e-2,"ref":{"id":9007199254740993.0}}`),
	); err != nil {
		t.Errorf("equivalent JSON numbers: %v", err)
	}
	if err := validateReturn(schema, []byte(`{"status":"done","ref":{"id":9007199254740992.0}}`)); err == nil {
		t.Error("lost a digit of an enum member")
	}
}

// A single unsupported keyword can turn off strict output for the whole offer.
// Numeric policy bounds still have to be checked by the receiving role.
func TestOneShotOffersUseTheSupportedSchemaVocabulary(t *testing.T) {
	t.Parallel()
	for name, schema := range map[string]string{
		"loss": lossSchema, "judge": stepJudgeSchema, "monitor": stepMonitorSchema,
		"escalation": stepMonitorSchemaEscalate, "title": sessionTitleSchema,
		"headline": sessionHeadlineSchema, "summary": epicSummarySchema, "report": epicReportSchema,
		"purpose": stepPurposeSchema,
	} {
		root, err := schemaRoot(schema)
		if err != nil {
			t.Fatal(err)
		}
		if err = schemaCheckNode("$", root); err != nil || root["additionalProperties"] != false {
			t.Errorf("%s needs a closed structured offer: %v", name, err)
		}
	}
}
