package alerts_test

import (
	"net/http"
	"os/exec"
	"testing"

	"github.com/joshsymonds/orrery/internal/deskstream"
)

const (
	// hostInboxAlert is the name of the rule that fires when an online host's oldest untaken inbox item has waited over
	// 5 minutes.
	hostInboxAlert = "OrreryHostInboxBehind"
	// hostInboxSummary is the summary the rule renders for host gnomon, which a notice's body is taken from.
	hostInboxSummary = "Host gnomon has had work waiting in its inbox for over 5 minutes."
)

// hostInboxBody is Alertmanager's webhook body for one firing OrreryHostInboxBehind on host gnomon.
const hostInboxBody = `{
  "version": "4",
  "status": "firing",
  "alerts": [
    {
      "status": "firing",
      "labels": {
        "alertname": "OrreryHostInboxBehind", "job": "orreryd", "instance": "synthetic-instance:9464",
        "host": "gnomon", "severity": "warning"
      },
      "annotations": {"summary": "Host gnomon has had work waiting in its inbox for over 5 minutes."}
    }
  ]
}`

// TestInboxFullnessAlertRuleFiresPast300s runs `promtool test rules observability/orrery-rules.test.yml`, the command
// `just alert-check` runs, from the repository root. It logs the output and fails when promtool fails. Those unit
// tests fire OrreryHostInboxBehind for a host whose oldest untaken item is 301 s old, and not for one 300 s old.
func TestInboxFullnessAlertRuleFiresPast300s(t *testing.T) {
	t.Parallel()
	cmd := exec.CommandContext(t.Context(), "promtool", "test", "rules", "observability/orrery-rules.test.yml")
	cmd.Dir = "../.."
	out, err := cmd.CombinedOutput()
	t.Logf("promtool test rules observability/orrery-rules.test.yml:\n%s", out)
	if err != nil {
		t.Fatalf("promtool test rules: %v", err)
	}
}

// TestInboxFullnessAlertRaisesNoticeNamingHost posts the webhook of one firing OrreryHostInboxBehind whose summary names
// host gnomon, and checks that the router raises a notice keyed by the alert name whose body names gnomon.
func TestInboxFullnessAlertRaisesNoticeNamingHost(t *testing.T) {
	t.Parallel()

	f := &fake{}
	r := newRouter(t, f)
	if got := post(attached(r), hostInboxBody); got != http.StatusOK {
		t.Fatalf("status = %d, want %d", got, http.StatusOK)
	}
	f.check(t, r,
		[]deskstream.Notice{deskNotice(hostInboxAlert, hostInboxSummary)},
		[]pushed{pushNotice(hostInboxAlert, hostInboxSummary)},
	)
}
