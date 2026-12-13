package fleetproof

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

var errProjection = errors.New("unsafe fleet receipt projection")

// ValidReceiptID accepts opaque public protocol handles, never path components supplied as paths.
func ValidReceiptID(id string) bool {
	const maxID = 96
	if id == "" || len(id) > maxID {
		return false
	}
	for index, char := range id {
		if char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || index > 0 && (char == '-' || char == '_') {
			continue
		}
		return false
	}
	return true
}

// RedactTuple projects independent installation facts in the same namespace as
// Seal. Publish this projection at installation; verification needs no alias key.
func (writer ReceiptWriter) RedactTuple(tuple *v1.ProofTuple) (*v1.ProofTuple, error) {
	projected := proto.CloneOf(tuple)
	if err := writer.project(projected); err != nil {
		return nil, err
	}
	return projected, nil
}

func (writer ReceiptWriter) project(message proto.Message) error {
	if writer.AliasKey == [sha256.Size]byte{} {
		return errors.New("missing private fleet alias key")
	}
	return walkProjection(message.ProtoReflect(), writer.AliasKey[:])
}

// A nil key selects strict read-side validation. No generic string is ever
// passed through: even a new string field in a reused journal message is private.
func walkProjection(message protoreflect.Message, key []byte) error {
	if !message.IsValid() || len(message.GetUnknown()) != 0 {
		return errProjection
	}
	var err error
	message.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		if field.IsList() {
			err = projectList(field, value.List(), key)
		} else {
			var projected protoreflect.Value
			projected, err = projectValue(field, value, key)
			if err == nil && key != nil && field.Kind() == protoreflect.StringKind {
				message.Set(field, projected)
			}
		}
		return err == nil
	})
	return err
}

func projectList(field protoreflect.FieldDescriptor, list protoreflect.List, key []byte) error {
	for index := range list.Len() {
		projected, err := projectValue(field, list.Get(index), key)
		if err != nil {
			return err
		}
		if key != nil && field.Kind() == protoreflect.StringKind {
			list.Set(index, projected)
		}
	}
	return nil
}

func projectValue(
	field protoreflect.FieldDescriptor,
	value protoreflect.Value,
	key []byte,
) (protoreflect.Value, error) {
	switch field.Kind() {
	case protoreflect.MessageKind:
		if field.IsMap() {
			return value, errProjection
		}
		return value, walkProjection(value.Message(), key)
	case protoreflect.EnumKind:
		if field.Enum().Values().ByNumber(value.Enum()) == nil {
			return value, errProjection
		}
	case protoreflect.StringKind:
		text, err := projectString(string(field.Name()), value.String(), key)
		return protoreflect.ValueOfString(text), err
	case protoreflect.BytesKind, protoreflect.GroupKind:
		return value, errProjection
	default:
		// Numeric readings and presence bits retain their original values.
	}
	return value, nil
}

func digestText(value string) bool {
	return len(value) == sha256.Size*2 && lowerHex(value)
}

func lowerHex(value string) bool {
	_, err := hex.DecodeString(value)
	return err == nil && strings.ToLower(value) == value
}

func gitObject(value string) bool {
	const gitSHA1Length = 40
	return digestText(value) || len(value) == gitSHA1Length && lowerHex(value)
}

func projectString(name, value string, key []byte) (string, error) {
	switch {
	case value == "":
		return "", errProjection
	case name == "exercise_id" || name == "receipt_id" || name == "scenario_id":
		if !ValidReceiptID(value) {
			return "", errProjection
		}
	case name == "sha256" || strings.HasSuffix(name, "_sha256"):
		if !digestText(value) {
			return "", errProjection
		}
	case name == "commit" || strings.HasSuffix(name, "_commit") || name == "tree" || name == "blob":
		if !gitObject(value) {
			return "", errProjection
		}
	case !publicTerm(name, value):
		return privateTerm(name, value, key)
	}
	return value, nil
}

// Only protocol vocabulary, not arbitrary "safe-looking" words. Unknown
// version strings, tool names, device names and prose get opaque joins too.
func publicTerm(name, value string) bool {
	switch name {
	case "version":
		return regexp.MustCompile(`^v?[0-9]{1,10}(\.[0-9]{1,10}){0,3}$`).MatchString(value)
	case "explanation", "observation", "reason_code", "gap_codes":
		return containsWord(value, "capacity contention pressure exclusive waiting queued grant release decline "+
			"hold reconcile handoff relief progress stalled interrupted lost denied site-bound policy locality "+
			"budget price unavailable missing timeout uncertain failed cleanup spot retired superseded recovery")
	case "platform", "family", "device_family", "icd", "heap_kind":
		return containsWord(
			value,
			"linux darwin amd64 arm64 linux-amd64 linux-arm64 amd AMD vulkan Vulkan radv RADV shared dedicated",
		)
	case "action", "kind", "direction", "cache_scope", "progress_unit":
		return containsWord(
			value,
			"list launch create interrupt terminate retire destroy stop start provision release "+
				"report dump input output log artifact upload download send return inbound outbound origin destination "+
				"attempt request project workload isolated private shared bytes tests files items steps records",
		)
	case "workload_id":
		if containsWord(value, "oracle-check strict-suite relocation") {
			return true
		}
		fallthrough
	case "slot", "profile":
		return containsWord(
			value,
			"amber blue coral jade oracle strict check check-changed command source suite full gate stall pressure",
		)
	default:
		return false
	}
}

func containsWord(value, vocabulary string) bool {
	return !strings.Contains(value, " ") && strings.Contains(" "+vocabulary+" ", " "+value+" ")
}

func privateTerm(name, value string, key []byte) (string, error) {
	prefix := "id-"
	switch name {
	case "explanation", "observation", "reason_code", "gap_codes":
		prefix = "private-reason-"
	}
	if key == nil {
		if suffix, ok := strings.CutPrefix(value, prefix); ok && digestText(suffix) {
			return value, nil
		}
		return "", errProjection
	}
	// Hash even alias-shaped inputs. Otherwise a private name could impersonate
	// another join. The same domain across all ID fields preserves cross-links.
	mac := hmac.New(sha256.New, key)
	if _, err := mac.Write([]byte(value)); err != nil {
		return "", errProjection
	}
	return prefix + hex.EncodeToString(mac.Sum(nil)), nil
}
