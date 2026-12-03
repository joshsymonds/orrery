package fleethost_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/node"
)

// TestFleetIsProtobufResultCodeMapsHolderErrors checks that each result_code a failed holder op can carry gives the error that
// the string code it replaced gave: a gone holder matches holder.ErrGone, an unattachable one holder.ErrUnattachable, and a
// holder that did not answer both holder.ErrUnattachable and holder.ErrNoAnswer. The other failures, which have no holder
// error, are errors that their detail names. The pane codes give the node errors, and an unavailable Work matches
// holderhost.ErrUnreachable. A holder that is live already is not an error: Launch adopts it, as adopt_test checks.
func TestFleetIsProtobufResultCodeMapsHolderErrors(t *testing.T) {
	t.Parallel()
	holderCases := []struct {
		code   fleetv1.ResultCode
		detail string
		want   []error
		not    []error
	}{
		{
			code:   fleetv1.ResultCode_RESULT_CODE_GONE,
			detail: "gone detail",
			want:   []error{holder.ErrGone},
			not:    []error{holder.ErrUnattachable, holder.ErrNoAnswer},
		},
		{
			code:   fleetv1.ResultCode_RESULT_CODE_UNATTACHABLE,
			detail: "unattachable detail",
			want:   []error{holder.ErrUnattachable},
			not:    []error{holder.ErrGone, holder.ErrNoAnswer},
		},
		{
			code:   fleetv1.ResultCode_RESULT_CODE_NO_ANSWER,
			detail: "no-answer detail",
			want:   []error{holder.ErrUnattachable, holder.ErrNoAnswer},
			not:    []error{holder.ErrGone},
		},
		{code: fleetv1.ResultCode_RESULT_CODE_FAILED, detail: "failed detail"},
		{code: fleetv1.ResultCode_RESULT_CODE_REFUSED, detail: "refused detail"},
		{code: fleetv1.ResultCode_RESULT_CODE_INTERRUPTED, detail: "interrupted detail"},
		{code: fleetv1.ResultCode_RESULT_CODE_CANCELED, detail: "canceled detail"},
		{code: fleetv1.ResultCode_RESULT_CODE_UNKNOWN, detail: "unknown detail"},
	}
	for _, tc := range holderCases {
		keeper := &fakeKeeper{}
		keeper.reply = replying(&fleetv1.Result{Detail: tc.detail, ResultCode: tc.code}, nil)
		_, err := newHost(keeper).Launch(t.Context(), holderhost.Spec{Session: "session-a"})
		if err == nil {
			t.Fatalf("Launch with result_code %s = nil, want an error", tc.code)
		}
		if !strings.Contains(err.Error(), tc.detail) {
			t.Errorf(
				"Launch with result_code %s = %v, want an error that carries the detail %q",
				tc.code,
				err,
				tc.detail,
			)
		}
		for _, want := range tc.want {
			if !errors.Is(err, want) {
				t.Errorf("Launch with result_code %s = %v, want an error that matches %v", tc.code, err, want)
			}
		}
		for _, not := range tc.not {
			if errors.Is(err, not) {
				t.Errorf("Launch with result_code %s = %v, want an error that does not match %v", tc.code, err, not)
			}
		}
	}

	paneCases := []struct {
		code fleetv1.ResultCode
		want error
	}{
		{code: fleetv1.ResultCode_RESULT_CODE_QUESTION_NOT_OPEN, want: node.ErrQuestionNotOpen},
		{code: fleetv1.ResultCode_RESULT_CODE_PANE_IN_MODE, want: node.ErrPaneInMode},
		{code: fleetv1.ResultCode_RESULT_CODE_REFUSED, want: node.ErrRefused},
		{code: fleetv1.ResultCode_RESULT_CODE_FAILED, want: node.ErrRefused},
		{code: fleetv1.ResultCode_RESULT_CODE_UNAVAILABLE, want: holderhost.ErrUnreachable},
	}
	for _, tc := range paneCases {
		keeper := &fakeKeeper{}
		keeper.reply = replying(&fleetv1.Result{Detail: "pane detail", ResultCode: tc.code}, nil)
		err := newHost(keeper).DeclinePane(t.Context(), "%3", "question-hash")
		if !errors.Is(err, tc.want) {
			t.Errorf("DeclinePane with result_code %s = %v, want an error that matches %v", tc.code, err, tc.want)
		}
	}
}

// TestFleetIsProtobufResultHasNoStringCode checks that a Result carries no string code: the descriptor of fleetv1.Result has
// no string field named code, and neither does its Go struct.
func TestFleetIsProtobufResultHasNoStringCode(t *testing.T) {
	t.Parallel()
	fields := (&fleetv1.Result{}).ProtoReflect().Descriptor().Fields()
	for i := range fields.Len() {
		field := fields.Get(i)
		if field.Name() == protoreflect.Name("code") && field.Kind() == protoreflect.StringKind {
			t.Errorf("fleetv1.Result has the string field %s, want none", field.FullName())
		}
	}
	goType := reflect.TypeOf(fleetv1.Result{})
	for i := range goType.NumField() {
		field := goType.Field(i)
		if strings.EqualFold(field.Name, "code") && field.Type.Kind() == reflect.String {
			t.Errorf("fleetv1.Result has the Go string field %s, want none", field.Name)
		}
	}
}
