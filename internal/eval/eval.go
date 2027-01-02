// Package eval runs evaluation campaigns through native Vada steps.
package eval

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/joshsymonds/vada/internal/eval/campaign"
	"github.com/joshsymonds/vada/internal/eval/corpus"
)

const (
	blindCommand   = "blind"
	compareCommand = "compare"
)

type config struct {
	campaign.Config
	Corpus                                          []string
	Socket, Caller, Trees, Ledger, ControllerConfig string
	Generation                                      int64
}

type study struct {
	cfg  config
	data corpus.Data
	run  campaign.Run
}

func readJSON(path string, target any) error {
	b, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return fmt.Errorf("read input: %w", err)
	}
	if json.Unmarshal(b, target, json.RejectUnknownMembers(true)) != nil {
		return errors.New("invalid JSON or unknown fields")
	}
	return nil
}

func loadStudy(path, dir string, archive bool) (s study, err error) {
	if configErr := readJSON(path, &s.cfg); configErr != nil {
		return study{}, configErr
	}
	sources := make([]io.Reader, 0, len(s.cfg.Corpus))
	var files []*os.File
	defer func() {
		for _, f := range files {
			err = errors.Join(err, f.Close())
		}
	}()
	for _, p := range s.cfg.Corpus {
		if !filepath.IsAbs(p) {
			return study{}, errors.New("corpus paths must be absolute")
		}
		f, openErr := os.Open(filepath.Clean(p))
		if openErr != nil {
			return study{}, fmt.Errorf("open corpus: %w", openErr)
		}
		files = append(files, f)
		sources = append(sources, f)
	}
	s.data, err = corpus.Read(sources...)
	if err != nil {
		return study{}, fmt.Errorf("read corpus: %w", err)
	}
	plan := campaign.Plan
	if archive {
		plan = campaign.Archive
	}
	plans, err := plan(s.cfg.Config, s.data.Cases)
	if err != nil {
		return study{}, fmt.Errorf("plan campaign: %w", err)
	}
	b, err := json.Marshal(s.cfg, json.Deterministic(true))
	if err != nil {
		return study{}, fmt.Errorf("freeze configuration: %w", err)
	}
	key := fmt.Sprintf("%x", sha256.Sum256(append(b, s.data.Digest...)))
	s.run = campaign.Run{Dir: dir, Config: s.cfg.Config, Fingerprint: key, Plans: plans}
	return s, nil
}

type options struct {
	config, dir, grades, baseline, model, id string
	history, verify, jsonl, summaries        bool
	maxQuestions                             int
}

func parse(verb string, args []string) (options, error) {
	var o options
	f := flag.NewFlagSet("eval", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.StringVar(&o.config, "config", "", "campaign JSON")
	f.StringVar(&o.dir, "dir", "", "private campaign directory")
	f.StringVar(&o.grades, "grades", "", "blind grades JSON")
	f.StringVar(&o.baseline, "baseline", "", "baseline profile JSON")
	if verb == blindCommand {
		f.BoolVar(&o.summaries, "summaries", false, "include unredacted review summaries")
	}
	if verb == compareCommand {
		f.BoolVar(&o.jsonl, "jsonl", false, "emit one trial per line")
	}
	f.BoolVar(&o.history, "history", false, "include historical measurements")
	f.BoolVar(&o.verify, "verify", false, "verify eligible engineering patches offline")
	f.StringVar(&o.model, "model", "", "pinned judge model")
	f.StringVar(&o.id, "id", "", "one blind answer ID")
	f.IntVar(&o.maxQuestions, "max-questions", 0, "judge pair limit")
	if f.Parse(args) != nil || f.NArg() != 0 || o.config == "" {
		return o, errors.New("expected --config FILE and eval options, see docs/eval.md")
	}
	return o, nil
}

// Command is the entry point for vada eval. Only run and resume start candidate steps.
func Command(ctx context.Context, args []string, out io.Writer, getenv func(string) string) error {
	if len(args) == 0 {
		return errors.New("expected an eval subcommand, see docs/eval.md")
	}
	switch args[0] {
	case scenarioCommand, calibrationCommand, pooledCommand, "questions":
		return rubricCommand(ctx, args, out, getenv)
	}
	o, err := parse(args[0], args[1:])
	if err != nil {
		return err
	}
	if args[0] != "plan" && !filepath.IsAbs(o.dir) {
		return errors.New("use an absolute --dir for private results")
	}
	s, err := loadStudy(o.config, o.dir, args[0] == blindCommand || args[0] == compareCommand)
	if err != nil {
		return err
	}
	switch args[0] {
	case "plan":
		return s.preview(out)
	case "run", "resume":
		if startErr := s.start(ctx, args[0] == "resume"); startErr != nil {
			return startErr
		}
		return s.compare(ctx, out, options{})
	case blindCommand:
		return s.blind(ctx, out, o.history, o.summaries)
	case "judge":
		return s.judge(ctx, o, out, getenv)
	case compareCommand:
		return s.compare(ctx, out, o)
	default:
		return errors.New("unknown eval command")
	}
}

func (s study) preview(out io.Writer) error {
	steps := 0
	for _, p := range s.run.Plans {
		steps += len(p.Jobs)
	}
	_, err := fmt.Fprintf(out, "%d trials, %d steps, %s per trial, fingerprint %s\n", len(s.run.Plans), steps,
		time.Duration(s.cfg.TimeoutSeconds)*time.Second, s.run.Fingerprint)
	return errors.Join(err)
}
