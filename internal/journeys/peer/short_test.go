package peer

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestShortCallsRequireAKnownRoleAndARealPrompt(t *testing.T) {
	t.Parallel()
	for name, fields := range map[string]string{"title": "title", "headline": "headline,summary", "closure": "closed,why", "epic-report": "why", "epic-summary": "summary", "purpose": "purpose", "step-judge": "reason,verdict"} {
		keys, err := json.Marshal(strings.Split(fields, ","))
		if err != nil {
			t.Fatal(err)
		}
		args := []string{
			"-p",
			"--model",
			"small",
			"--output-format",
			"json",
			"--json-schema",
			`{"required":` + string(keys) + "}",
		}
		if ShortRole(args) != name {
			t.Errorf("did not identify %s", name)
		}
		var out bytes.Buffer
		err = Short(t.Context(), args, strings.NewReader("private prompt"), &out, func(p Request) error {
			if p.Model != "small" || p.Prompt != "private prompt" {
				t.Error("lost request")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Type    string
			Subtype string
			Error   *bool          `json:"is_error"`
			Result  map[string]any `json:"structured_output"`
		}
		if json.Unmarshal(out.Bytes(), &body) != nil || body.Type != "result" || body.Subtype != "success" ||
			body.Error == nil ||
			*body.Error ||
			strings.Contains(out.String(), "private prompt") {
			t.Fatal("bad result frame")
		}
		for _, key := range strings.Split(fields, ",") {
			if _, ok := body.Result[key]; !ok {
				t.Errorf("missing %s", key)
			}
		}
		if err := Short(
			t.Context(),
			args,
			strings.NewReader(""),
			&out,
			func(Request) error { return nil },
		); err == nil {
			t.Error("answered an empty input")
		}
	}
	if ShortRole([]string{"--output-format", "json", "--json-schema", `{"required":["not_a_role"]}`}) != "" {
		t.Fatal("unrecognized role accepted")
	}
}
