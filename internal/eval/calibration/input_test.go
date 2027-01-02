package calibration

import (
	"bytes"
	"encoding/json/v2"
	"strings"
	"testing"
	"testing/iotest"
)

const example = `{"ID":"a","Cluster":"family","Split":"calibration","Model":"example/a-1","Criterion":"rigidity","Version":"v1","Label":true,"Probability":0.9,"USD":null}`

func TestRejectInvalidRows(t *testing.T) {
	change := func(before, after string) string { return strings.Replace(example, before, after, 1) }
	for name, input := range map[string]string{
		"empty":               "",
		"blank line":          example + "\n\n",
		"unknown member":      change("}", `,"private":"sensitive"}`),
		"duplicate member":    change("}", `,"ID":"b"}`),
		"wrong case":          change("Label", "label"),
		"trailing value":      example + " null",
		"null":                "null",
		"missing Label":       change(`"Label":true,`, ""),
		"missing Probability": change(`"Probability":0.9,`, ""),
		"missing USD":         change(`,"USD":null`, ""),
		"empty version":       change("v1", ""),
		"padded id":           change(`"a"`, `" a"`),
		"control":             change("family", `a\nb`),
		"null model":          change(`"example/a-1"`, "null"),
		"bad split":           change("calibration", "test"),
		"bad label":           change("true", "1"),
		"negative":            change("0.9", "-0.1"),
		"excess":              change("0.9", "1.01"),
		"charge":              change("null", "-0.01"),
		"overflow":            change("null", "1e400"),
	} {
		var out bytes.Buffer
		err := Run(strings.NewReader(input), &out)
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), "sensitive") {
			t.Errorf("%s: error %v, output %s", name, err, &out)
		}
	}
}

func TestRejectLeakageAndConflicts(t *testing.T) {
	other := strings.Replace(example, "example/a-1", "example/b-1", 1)
	holdout := strings.Replace(other, "calibration", "holdout", 1)
	for reason, second := range map[string]string{
		"duplicate":              example,
		"cluster crosses splits": strings.NewReplacer(`"a"`, `"b"`, "rigidity", "support", "v1", "v2").Replace(holdout),
		"inconsistent cluster":   strings.Replace(holdout, "family", "other", 1),
		"inconsistent label":     strings.Replace(other, "true", "false", 1),
		"unresolved":             strings.Replace(other, "true", "null", 1),
	} {
		var out bytes.Buffer
		err := Run(strings.NewReader(example+"\n"+second), &out)
		if err == nil || !strings.Contains(err.Error(), "line 2") || out.Len() != 0 {
			t.Errorf("%s: error %v, output %s", reason, err, &out)
		}
	}
}

func TestSparseCalibrationStaysManual(t *testing.T) {
	var out bytes.Buffer
	if err := Run(strings.NewReader(example), &out); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Groups []struct {
			Thresholds  any
			Diagnostics []string
		}
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Groups) != 1 || got.Groups[0].Thresholds != nil || len(got.Groups[0].Diagnostics) == 0 {
		t.Fatalf("expected a manual group with diagnostics, got %s", &out)
	}
}

type shortWriter struct{}

func (shortWriter) Write([]byte) (int, error) { return 1, nil }

func TestIOFailures(t *testing.T) {
	var out bytes.Buffer
	if err := Run(iotest.ErrReader(bytes.ErrTooLarge), &out); err == nil || out.Len() != 0 {
		t.Fatalf("read error %v, output %s", err, &out)
	}
	if err := Run(strings.NewReader(example), shortWriter{}); err == nil {
		t.Fatal("missed truncated report")
	}
}
