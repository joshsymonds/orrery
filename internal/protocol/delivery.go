package protocol

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
)

// Session hints select the displayed tool schema without a service call.
// Authorization always uses the invocation in the controller's record.
func deliveryHints() map[string]string {
	return map[string]string{
		"c1": "discovery",
		"c2": "materiality",
		"c3": "verification",
		"c4": "decision",
		"c5": "closure",
		"c6": "mapping",
		"c7": "experiment",
		"c8": "assessment",
		"c9": "convergence",
		"ca": "deliberation",
		"cb": "journeys",
		"cc": "revision",
		"cd": "scope",
		"ce": "arbitration",
		"d1": "Director",
		"e1": "Engineer",
		"a1": "Implementer",
		"e2": "Reviewer",
		"a2": "Specialist",
		"b1": "Shipper",
		"b2": "delivery",
	}
}

// NewDeliverySession returns a fresh session ID for a role.
func NewDeliverySession(role string) string {
	var nonce [11]byte
	rand.Read(nonce[:])
	tag := "00"
	for code, name := range deliveryHints() {
		if name == role {
			tag = code
		}
	}
	return deliverySessionPrefix + tag + hex.EncodeToString(nonce[:])
}

// DeliveryRoleHint returns the display hint or an empty string for an unrecognized session.
func DeliveryRoleHint(id string) string {
	if !DeliverySession(id) {
		return ""
	}
	const start = len(deliverySessionPrefix)
	return deliveryHints()[id[start:start+2]]
}

// ServiceThread identifies the reserved address space for durable service
// conversations. Membership is a routing hint only.
func ServiceThread(id string) bool {
	return DeliverySession(id) && id[len(deliverySessionPrefix):len(deliverySessionPrefix)+2] == "f0"
}

// ServiceID derives a stable address from a controller-owned identity.
func ServiceID(key string) string {
	const prefix = deliverySessionPrefix + "f0"
	sum := sha256.Sum256([]byte(key))
	return prefix + hex.EncodeToString(sum[:])[:deliverySessionLen-len(prefix)]
}
