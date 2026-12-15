package fleettransport

import (
	"errors"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// ReviewedVersion is the only managed-gate exchange this build executes. A
// descriptor with any other version is refused before execution, never ignored.
const ReviewedVersion = 1

// ErrReviewed means the managed-gate exchange is absent, unknown or incomplete.
// Its message never names the rejected bytes.
var ErrReviewed = errors.New("invalid reviewed exchange")

// checkReviewed accepts only an absent descriptor (a legacy manifest) or a
// complete v1 descriptor. Partial support is never executed.
func checkReviewed(exchange *wire.ReviewedExchange) error {
	if exchange == nil {
		return nil
	}
	if exchange.GetVersion() != ReviewedVersion {
		return ErrReviewed
	}
	if !positiveBlob(exchange.GetSource()) || !positiveBlob(exchange.GetRequest()) {
		return ErrReviewed
	}
	if !validSHA256(exchange.GetTransferSha256()) || len(exchange.GetOutputs()) == 0 {
		return ErrReviewed
	}
	for _, output := range exchange.GetOutputs() {
		if output.GetPath() == "" || output.GetDelivery() == wire.Delivery_DELIVERY_UNSPECIFIED {
			return ErrReviewed
		}
	}
	return nil
}

func positiveBlob(blob *wire.Blob) bool {
	return blob != nil && validSHA256(blob.GetSha256()) && blob.GetSizeBytes() > 0
}
