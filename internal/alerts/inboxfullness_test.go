package alerts_test

import (
	"net/http"
	"testing"

	"github.com/joshsymonds/vada/internal/deskstream"
)

const (
	// hostInboxAlert is the name of the rule that fires when an online host's oldest untaken inbox item has waited over
	// 5 minutes.
	hostInboxAlert = "VadaHostInboxBehind"
	// hostInboxSummary is the summary the rule renders for host gnomon, which a notice's body is taken from.
	hostInboxSummary = "Host gnomon has had work waiting in its inbox for over 5 minutes."
)

// hostInboxBody is Alertmanager's webhook body for one firing VadaHostInboxBehind on host gnomon.
const hostInboxBody = `{
  "version": "4",
  "status": "firing",
  "alerts": [
    {
      "status": "firing",
      "labels": {
        "alertname": "VadaHostInboxBehind", "job": "vadad", "instance": "synthetic-instance:9464",
        "host": "gnomon", "severity": "warning"
      },
      "annotations": {"summary": "Host gnomon has had work waiting in its inbox for over 5 minutes."}
    }
  ]
}`

// TestInboxFullnessAlertRaisesNoticeNamingHost posts the webhook of one firing VadaHostInboxBehind whose summary names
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
