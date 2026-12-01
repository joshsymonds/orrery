package summary_test

import (
	"testing"
)

// The summaries of a pane name the pane's directory in the base URL they send requests to, when that base URL is a
// loopback http URL. The gateway reads the directory from there, so the summary is sent with the account it resolves to.
const (
	exampleLoopbackBaseURL = "http://127.0.0.1:4110/ctx/example-context"
	exampleDirectory       = "/home/ada/Work/acme"
	exampleDirectedBaseURL = "http://127.0.0.1:4110/dir/%2Fhome%2Fada%2FWork%2Facme/ctx/example-context"
)

func TestGatewayDirectoryOwnCallsSummaryNamesDirectory(t *testing.T) {
	tests := []struct {
		name    string
		dir     string
		models  map[string]string
		wantURL string
		model   string
	}{
		{
			name:    "pane directory named",
			dir:     exampleDirectory,
			models:  map[string]string{exampleContext: exampleModel},
			wantURL: exampleDirectedBaseURL,
			model:   exampleModel,
		},
		{
			name:    "no directory known",
			dir:     "",
			models:  map[string]string{exampleContext: exampleModel},
			wantURL: exampleLoopbackBaseURL,
			model:   exampleModel,
		},
		{
			// The directory's own ctx segment is not a context: the model is the one the base URL's context maps to, read
			// before the directory is named in it.
			name:    "model read before the directory",
			dir:     "/home/ada/ctx/acme",
			models:  map[string]string{exampleContext: exampleModel, "acme": "example-other-model"},
			wantURL: "http://127.0.0.1:4110/dir/%2Fhome%2Fada%2Fctx%2Facme/ctx/example-context",
			model:   exampleModel,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, tc.models, 0)
			r.place(t, "reply", validReply)
			job := r.job(false)
			job.BaseURL = exampleLoopbackBaseURL
			job.Dir = tc.dir
			if err := r.s.Summarize(t.Context(), job); err != nil {
				t.Fatalf("Summarize: %v", err)
			}

			want := argvFor(tc.model, baseURLSettings(tc.wantURL), exampleSystem)
			if got := onlyCall(t, r.bin).args; got != want {
				t.Fatalf("argv = %q, want %q", got, want)
			}
			assertEnv(t, r.bin, []string{"ORRERY_SUMMARIZER=1", "ANTHROPIC_BASE_URL=" + tc.wantURL})
		})
	}
}
