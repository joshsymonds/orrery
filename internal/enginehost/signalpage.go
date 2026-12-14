package enginehost

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Tokens expire with the daemon. They contain neither raw selectors nor scope.
type signalSigner string

func (key signalSigner) seal(parts ...any) (string, error) {
	mac := hmac.New(sha256.New, []byte(key))
	enc := json.NewEncoder(mac)
	for _, part := range parts {
		if err := enc.Encode(part); err != nil {
			return "", fmt.Errorf("bind signal read: %w", err)
		}
	}
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func signalDenied() error { return refuseEpic(connect.CodePermissionDenied, "signal access denied") }
func signalStale() error {
	return refuseEpic(connect.CodeFailedPrecondition, "snapshot or selection changed; restart without page")
}
func signalInvalid() error {
	return refuseEpic(connect.CodeInvalidArgument, "invalid signal selection")
}

type signalPage struct {
	signer    signalSigner
	snapshot  string
	at        time.Time
	input     *v1.SignalPage
	selection string
}

func (key signalSigner) beginPage(
	scope SignalScope,
	at time.Time,
	generation string,
	req proto.Message,
) (signalPage, error) {
	query := proto.Clone(req)
	msg := query.ProtoReflect()
	field := msg.Descriptor().Fields().ByName("page")
	input, ok := msg.Get(field).Message().Interface().(*v1.SignalPage)
	if !ok {
		return signalPage{}, signalInvalid()
	}
	msg.Clear(field)
	stamp := at.UnixMicro()
	if token := input.GetSnapshot(); token != "" {
		raw, _, _ := strings.Cut(token, ".")
		var err error
		stamp, err = strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return signalPage{}, signalStale()
		}
	} else if input.GetCursor() != "" {
		return signalPage{}, signalStale()
	}
	sig, err := key.seal(scope, generation, stamp)
	if err != nil {
		return signalPage{}, err
	}
	snapshot := fmt.Sprintf("%d.%s", stamp, sig)
	if input.GetSnapshot() != "" && input.GetSnapshot() != snapshot {
		return signalPage{}, signalStale()
	}
	selection, err := key.seal(snapshot, proto.MessageName(query), query)
	if err != nil {
		return signalPage{}, err
	}
	if cursor := input.GetCursor(); cursor != "" {
		tag, _, found := strings.Cut(cursor, ".")
		if !found || tag != selection {
			return signalPage{}, signalStale()
		}
	}
	return signalPage{
		signer:    key,
		snapshot:  snapshot,
		at:        time.UnixMicro(stamp),
		input:     input,
		selection: selection,
	}, nil
}

type window struct {
	start, end int
	result     *v1.SignalPageResult
}

// Bind the next offset to the exact authorized projection, including evidence
// joined after the broker lock was dropped. Revalidate before slicing.
func (p signalPage) bounds(total, limit int, all proto.Message) (window, error) {
	sanitize(all)
	if n := int(p.input.GetLimit()); n > 0 {
		limit = min(n, commandMetricsMax)
	}
	identity, err := p.signer.seal(p.selection, all)
	if err != nil {
		return window{}, err
	}
	token := func(i int) (string, error) {
		sig, e := p.signer.seal(identity, i)
		return p.selection + "." + strconv.Itoa(i) + "." + sig, e
	}
	start := 0
	if cursor := p.input.GetCursor(); cursor != "" {
		_, rest, _ := strings.Cut(cursor, ".")
		raw, _, _ := strings.Cut(rest, ".")
		start, err = strconv.Atoi(raw)
		expected, e := token(start)
		if err != nil || e != nil || start <= 0 || start >= total || cursor != expected {
			return window{}, signalStale()
		}
	}
	if total < 0 {
		return window{}, signalInvalid()
	}
	end := start + min(limit, total-start)
	omitted := total - end
	if omitted < 0 {
		return window{}, signalInvalid()
	}
	result := &v1.SignalPageResult{
		Snapshot: p.snapshot,
		AsOfMs:   p.at.UnixMilli(),
		Total:    uint64(total),
		Omitted:  uint64(omitted),
	}
	if end < total {
		result.NextCursor, err = token(end)
		if err != nil {
			return window{}, err
		}
	}
	return window{start: start, end: end, result: result}, nil
}

func pageRows[T any](rows []T, w window, base int) []T {
	return rows[min(len(rows), max(0, w.start-base)):min(len(rows), max(0, w.end-base))]
}
