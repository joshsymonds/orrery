package eval

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"

	"github.com/joshsymonds/vada/internal/eval/calibration"
	"github.com/joshsymonds/vada/internal/eval/questions"
	"github.com/joshsymonds/vada/internal/eval/scenarios"
	"github.com/joshsymonds/vada/internal/eval/yield"
)

const pooledCommand = "pooled"
const scenarioCommand = "scenarios"
const calibrationCommand = "calibrate"

// Rubric tools run independently of any campaign or controller. Keep live
// grading flags specific to questions so an offline command cannot spend.
func rubricCommand(ctx context.Context, args []string, out io.Writer, getenv func(string) string) error {
	verb := args[0]
	f := flag.NewFlagSet(verb, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	var input, model, dir string
	var live, paired bool
	var limit int
	if verb == scenarioCommand {
		f.BoolVar(&paired, "paired", false, "generate paired specialist controls")
		f.StringVar(&dir, "dir", "", "new absolute output directory")
	} else {
		f.StringVar(&input, "input", "", "private JSONL file")
	}
	budget := calibration.DefaultBudget()
	if verb == calibrationCommand {
		f.IntVar(
			&budget.MinClustersPerDecision,
			"min-clusters",
			budget.MinClustersPerDecision,
			"independent clusters per decision direction",
		)
		f.Float64Var(
			&budget.MaxFalseAcceptRate,
			"max-wrong-yes",
			budget.MaxFalseAcceptRate,
			"wrong fraction among yes decisions",
		)
		f.Float64Var(
			&budget.MaxFalseRejectRate,
			"max-wrong-no",
			budget.MaxFalseRejectRate,
			"wrong fraction among no decisions",
		)
	}
	if verb == "questions" {
		f.StringVar(&model, "model", "", "pinned provider/model")
		f.BoolVar(&live, "live", false, "submit one proposition per call")
		f.IntVar(&limit, "max-questions", 0, "maximum number of calls")
	}
	if err := f.Parse(args[1:]); err != nil || f.NArg() != 0 {
		return errors.New("invalid rubric options, see docs/eval.md")
	}
	if verb == scenarioCommand {
		return writeScenarios(ctx, dir, paired)
	}
	if input == "" {
		return errors.New("expected --input FILE")
	}
	if verb == pooledCommand {
		return pooledReport(input, out)
	}
	file, err := os.Open(filepath.Clean(input))
	if err != nil {
		return errors.Join(err)
	}
	defer file.Close()
	if verb == calibrationCommand {
		return errors.Join(budget.Run(file, out))
	}
	if model == "" || live && limit < 1 {
		return errors.New("questions requires --model and a positive --max-questions for --live")
	}
	return errors.Join(questions.Run(ctx, file, out, model, limit, live, getenv))
}

// A study is already adjudicated. Neither the model route nor a reference
// answer determines validity here.
func pooledReport(input string, out io.Writer) error {
	// Preserve the difference between an absent measurement and measured zero.
	var data struct {
		Clean   string
		Issues  []yield.Issue
		Reviews []struct {
			yield.Review
			WallMS *int64
		}
	}
	if err := readJSON(input, &data); err != nil {
		return err
	}
	if data.Reviews == nil || data.Issues == nil {
		return errors.New("expected explicit Reviews and Issues arrays")
	}
	study := yield.Study{Clean: data.Clean, Issues: data.Issues}
	for _, item := range data.Reviews {
		if item.WallMS == nil || item.Findings == nil {
			return errors.New("expected measured WallMS and explicit Findings for each review")
		}
		item.Review.WallMS = *item.WallMS
		study.Reviews = append(study.Reviews, item.Review)
	}
	rows, err := yield.Score(study)
	if err != nil {
		return errors.Join(err)
	}
	return writeLine(out, rows)
}

func writeScenarios(ctx context.Context, dir string, paired bool) error {
	if !filepath.IsAbs(dir) {
		return errors.New("use an absolute --dir for scenarios")
	}
	if paired {
		return errors.Join(scenarios.WriteControls(ctx, dir))
	}
	return errors.Join(scenarios.Write(ctx, dir))
}
