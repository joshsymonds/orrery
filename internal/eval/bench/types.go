// Package bench defines the offline interchange for the Vada comparison.
// JSON uses the exported field names verbatim. Only Input is candidate-visible.
package bench

// Case represents a Discovery packet with five specialist prompts or
// an engineering starting state. Repo is a logical alias. Revision is a git commit.
// Cluster groups related cases across all partitions.
type Case struct {
	ID      string
	Cluster string
	Split   string // development, calibration, holdout
	Input   Input
	Gold    Gold
}

// Input contains only candidate-visible data.
type Input struct {
	Kind        string // discovery or engineering
	Repo        string
	Revision    string
	Prompt      string            // neutral shared prompt or engineering brief
	Specialists map[string]string // axis -> original role prompt, empty for engineering
}

// Axes lists the five Discovery specialties in worker order.
//
//nolint:gochecknoglobals // Shared read-only order in the replay protocol.
var Axes = []string{
	"conformance",
	"rigidity",
	"controls",
	"performance",
	"parsimony",
}

// Gold holds private historical answers and evidence.
type Gold struct {
	Evidence []Finding // independently supported or recorded, per Basis
	Runs     []Record
	Oracle   *Oracle // only verified executable engineering cases
	Notes    string
}

// Record describes one historical invocation.
type Record struct {
	ID        string
	Role      string
	Axis      string
	Model     string
	Status    string
	Answer    string
	Revision  string
	StartMS   int64
	EndMS     int64
	Tokens    int64
	ListUSD   *float64
	RoutedUSD *float64
}

// Finding records a submitted or independently verified issue.
type Finding struct {
	ID        string
	Axis      string
	Claim     string
	Anchor    string
	Reproduce string
	Basis     string // Basis e.g. closure, verified, candidate
}

// Oracle pins the hidden test and regression control.
type Oracle struct {
	Patch    string // hidden verifier unified diff relative to base
	Check    []string
	Preserve []string // argv for target and regression gates
	Failure  string   // nonempty literal expected baseline failure
}

// Response is generated against one Input. No gold is sent.
type Response struct {
	Findings []Finding
	Patch    string
	Summary  string
}

// Trial is one complete pipeline invocation per case, profile and repeat.
// Status: complete, blocked, timeout, harness_failure, infrastructure, ungraded.
// Absent measurements are unknown. Rate metrics are fractions [0,1].
// Model/effort/harness/route identify the actual execution. Pipeline records
// the role configuration, e.g. five, three, specialist-controls, engineering.
type Trial struct {
	CaseID         string
	Cluster        string
	Split          string
	Kind           string // discovery or engineering
	Model          string
	Effort         string
	Harness        string
	Route          string
	Pipeline       string
	Repeat         int
	Status         string
	WallMS         int64
	RoutedUSD      *float64
	ListUSD        *float64
	JudgeUSD       *float64
	Metrics        map[string]float64
	ObservedTokens *int64 `json:",omitempty"` //nolint:tagliatelle // Preserve exported names in the trial interchange.
}
