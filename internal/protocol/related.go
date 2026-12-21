package protocol

import (
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/redact"
)

// HeaderCommandRelated carries a proposal only. Dropping it leaves a single
// ordinary StartCommand. Never encode a credential or raw HTTP control byte.
const HeaderCommandRelated = "Orrery-Command-Related"

// A proposal bigger than the entire Warden prompt cannot be judged. Bound
// even the encoded header to that budget before sending or decoding it.
const WardenPromptBytes = 26 << 10

var errRelated = errors.New("invalid, private or oversized related commands, omit related and submit separately")

func validRelated(plan [][]string) bool {
	for _, argv := range plan {
		if len(argv) == 0 || argv[0] == "" || !slices.Equal(argv, redact.Argv(argv)) {
			return false
		}
		for _, arg := range argv {
			if strings.ContainsRune(arg, 0) {
				return false
			}
		}
	}
	return len(plan) > 0
}

// EncodeRelated preserves argument boundaries across the command RPC.
func EncodeRelated(plan [][]string) (string, error) {
	raw, err := json.Marshal(plan)
	if err != nil || base64.RawURLEncoding.EncodedLen(len(raw)) > WardenPromptBytes || !validRelated(plan) {
		return "", errRelated
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeRelated validates untrusted metadata independently of the client.
func DecodeRelated(value string) ([][]string, error) {
	if len(value) > WardenPromptBytes {
		return nil, errRelated
	}
	data, err := base64.RawURLEncoding.DecodeString(value)
	var plan [][]string
	if err != nil || json.Unmarshal(data, &plan) != nil || !validRelated(plan) {
		return nil, errRelated
	}
	return plan, nil
}
