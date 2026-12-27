package protocol

import (
	"crypto/rand"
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
