package calibration

import (
	"bufio"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
)

// Row is one recorded judgment of a single versioned proposition.
// A nil Label, Probability or USD indicates an unresolved reference,
// missing answer or unknown charge respectively.
type Row struct {
	ID, Cluster, Split, Model, Criterion, Version string
	Label                                         *bool
	Probability, USD                              *float64
}

const (
	development = "development"
	calibration = "calibration"
	holdout     = "holdout"
)

type proposition struct {
	ID, Criterion, Version string
}

type identity struct {
	proposition
	Model string
}

type corpus struct {
	splits   map[string]string
	clusters map[string]string
	labels   map[proposition]*bool
	seen     map[identity]bool
}

func read(in io.Reader) ([]Row, error) {
	const maxLine = 64 << 20 // Same as the evaluation corpus importer.
	scanner := bufio.NewScanner(in)
	scanner.Buffer(nil, maxLine)
	index := corpus{
		splits:   make(map[string]string),
		clusters: make(map[string]string),
		labels:   make(map[proposition]*bool),
		seen:     make(map[identity]bool),
	}
	var rows []Row
	for scanner.Scan() {
		var row Row
		if err := decode(scanner.Bytes(), &row); err != nil {
			return nil, fmt.Errorf("line %d: %w", len(rows)+1, err)
		}
		if err := index.add(row); err != nil {
			return nil, fmt.Errorf("line %d: %w", len(rows)+1, err)
		}
		rows = append(rows, row)
	}
	if scanner.Err() != nil {
		return nil, fmt.Errorf("line %d: cannot read calibration row", len(rows)+1)
	}
	if len(rows) == 0 {
		return nil, errors.New("empty calibration input")
	}
	return rows, nil
}

func decode(line []byte, row *Row) error {
	if json.Unmarshal(line, row, json.RejectUnknownMembers(true)) != nil {
		return errors.New("invalid calibration JSON or unknown fields")
	}
	// Decoding into pointers alone would silently treat omitted fields as null.
	var fields map[string]jsontext.Value
	if json.Unmarshal(line, &fields) != nil || fields["Label"] == nil || fields["Probability"] == nil ||
		fields["USD"] == nil {
		return errors.New("expected explicit Label, Probability and USD")
	}
	return validate(row)
}

func validate(row *Row) error {
	for _, s := range []string{row.ID, row.Cluster, row.Model, row.Criterion, row.Version} {
		if s == "" || strings.TrimSpace(s) != s || strings.ContainsFunc(s, unicode.IsControl) {
			return errors.New("invalid case, cluster, model, criterion or version")
		}
	}
	if row.Split != development && row.Split != calibration && row.Split != holdout {
		return errors.New("invalid split")
	}
	if p := row.Probability; p != nil && (*p < 0 || *p > 1) {
		return errors.New("probability outside [0,1]")
	}
	if row.USD != nil && *row.USD < 0 {
		return errors.New("negative USD")
	}
	return nil
}

func (c corpus) add(r Row) error {
	if split, ok := c.splits[r.Cluster]; ok && split != r.Split {
		return errors.New("cluster crosses splits")
	}
	if cluster, ok := c.clusters[r.ID]; ok && cluster != r.Cluster {
		return errors.New("inconsistent cluster for case ID")
	}
	key := proposition{r.ID, r.Criterion, r.Version}
	id := identity{key, r.Model}
	if c.seen[id] {
		return errors.New("duplicate judgment")
	}
	if label, ok := c.labels[key]; ok && !sameLabel(label, r.Label) {
		return errors.New("inconsistent label for proposition")
	}
	c.splits[r.Cluster] = r.Split
	c.clusters[r.ID] = r.Cluster
	c.seen[id] = true
	c.labels[key] = r.Label
	return nil
}

func sameLabel(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
