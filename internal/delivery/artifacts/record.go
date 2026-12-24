package artifacts

// Phase is how far one Input's artifact has come.
type Phase string

// A Record in a failed or uncertain phase does nothing more until Retry, or until a Request brings accepted bytes.
const (
	Retrieving Phase = "retrieving"
	Building   Phase = "building"
	Ready      Phase = "ready"
	Failed     Phase = "failed"
	Uncertain  Phase = "uncertain"
)

// Record is the durable state of one Input. It holds plain values and survives a JSON round trip.
type Record struct {
	Key        string `json:"key"`
	Input      Input  `json:"input"`
	Repository string `json:"repository"`
	// TimeoutMillis bounds each build.
	TimeoutMillis int64  `json:"timeoutMillis,omitempty"`
	Phase         Phase  `json:"phase"`
	Reason        string `json:"reason,omitempty"`
	// Artifact is verified when the phase is ready. Before that it is the accepted artifact still to be obtained.
	Artifact  *Artifact  `json:"artifact,omitempty"`
	Consumers []Consumer `json:"consumers"`
	Builds    []Build    `json:"builds,omitempty"`
	// Fetches counts retrievals from trusted storage. Like a build or a transfer, each is committed before it starts,
	// so a crash can count one that never began and never omits one.
	Fetches   int        `json:"fetches,omitempty"`
	Transfers []Transfer `json:"transfers,omitempty"`
}

// Outstanding reports whether Advance has something to do.
func (r *Record) Outstanding() bool { return r.Phase == Retrieving || r.Phase == Building }

// Consumer is one party waiting for or using the artifact.
type Consumer struct {
	ID         string     `json:"id"`
	Acceptance Acceptance `json:"acceptance"`
}

// Build is one execution of the build command. Times are in Unix milliseconds.
type Build struct {
	ID       string `json:"id"`
	Decided  int64  `json:"decided"`
	Deadline int64  `json:"deadline,omitempty"`
	// Submitted is set once the command service has confirmed that it holds the command.
	Submitted bool   `json:"submitted,omitempty"`
	Ended     int64  `json:"ended,omitempty"`
	Phase     Phase  `json:"phase"`
	Evidence  string `json:"evidence,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// Transfer is what is known of the artifact at one destination.
type Transfer struct {
	Destination string `json:"destination"`
	Blob
	// Sends counts the times the content was sent there, and Sent the bytes that were read for it.
	Sends int   `json:"sends,omitempty"`
	Sent  int64 `json:"sent,omitempty"`
	// Verified is set when the destination's content was last read back and matched.
	Verified bool   `json:"verified,omitempty"`
	Checked  int64  `json:"checked,omitempty"`
	Reason   string `json:"reason,omitempty"`
}
