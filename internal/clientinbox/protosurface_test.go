package clientinbox_test

import (
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// call is one rpc the protocol names: where it is declared, the messages it takes and returns, and whether its
// responses stream.
type call struct {
	label   string
	file    protoreflect.FileDescriptor
	service protoreflect.Name
	rpc     protoreflect.Name
	input   protoreflect.Name
	output  protoreflect.Name
	stream  bool
}

// message is one message the protocol names, with the fields it has by name and number.
type message struct {
	label  string
	file   protoreflect.FileDescriptor
	name   protoreflect.Name
	fields map[protoreflect.Name]protoreflect.FieldNumber
}

// body is one member of ClientMessage's body oneof: the request message it is typed by, and the call that request is
// the input of.
type body struct {
	field   protoreflect.Name
	request protoreflect.Name
	file    protoreflect.FileDescriptor
	service protoreflect.Name
	rpc     protoreflect.Name
}

// findMessage returns the message named name in file, and fails the test when there is none.
func findMessage(
	t *testing.T,
	file protoreflect.FileDescriptor,
	name protoreflect.Name,
) protoreflect.MessageDescriptor {
	t.Helper()
	msg := file.Messages().ByName(name)
	if msg == nil {
		t.Fatalf("%s declares no message %s", file.Path(), name)
	}
	return msg
}

// findField returns the field of msg named name, and fails the test when msg has none.
func findField(t *testing.T, msg protoreflect.MessageDescriptor, name protoreflect.Name) protoreflect.FieldDescriptor {
	t.Helper()
	field := msg.Fields().ByName(name)
	if field == nil {
		t.Fatalf("%s has no field %s", msg.FullName(), name)
	}
	return field
}

// checkFields asserts that msg has each field of want, by name and by number.
func checkFields(
	t *testing.T,
	msg protoreflect.MessageDescriptor,
	want map[protoreflect.Name]protoreflect.FieldNumber,
) {
	t.Helper()
	for name, number := range want {
		field := msg.Fields().ByName(name)
		switch {
		case field == nil:
			t.Errorf("%s has no field %s", msg.FullName(), name)
		case field.Number() != number:
			t.Errorf("%s.%s is field %d, want %d", msg.FullName(), name, field.Number(), number)
		}
	}
}

// checkOneof asserts that each named field of msg is a member of the oneof named oneof.
func checkOneof(
	t *testing.T,
	msg protoreflect.MessageDescriptor,
	oneof protoreflect.Name,
	members []protoreflect.Name,
) {
	t.Helper()
	for _, name := range members {
		field := findField(t, msg, name)
		if owner := field.ContainingOneof(); owner == nil || owner.Name() != oneof {
			t.Errorf("%s.%s is not a member of oneof %s", msg.FullName(), name, oneof)
		}
	}
}

// checkMessageType asserts that field name of msg holds a message of the full name typ.
func checkMessageType(t *testing.T, msg protoreflect.MessageDescriptor, name protoreflect.Name,
	typ protoreflect.FullName,
) {
	t.Helper()
	field := findField(t, msg, name)
	if field.Message() == nil || field.Message().FullName() != typ {
		t.Errorf("%s.%s holds %v, want message %s", msg.FullName(), name, field.Message(), typ)
	}
}

// checkCall asserts that the call's service declares its rpc, that the rpc takes and returns the named messages of the
// file's package, and that it streams its responses only when the call says so.
func checkCall(t *testing.T, c call) {
	t.Helper()
	svc := c.file.Services().ByName(c.service)
	if svc == nil {
		t.Fatalf("%s declares no service %s", c.file.Path(), c.service)
	}
	method := svc.Methods().ByName(c.rpc)
	if method == nil {
		t.Fatalf("service %s declares no rpc %s", c.service, c.rpc)
	}
	if want := c.file.Package().Append(c.input); method.Input().FullName() != want {
		t.Errorf("%s takes %s, want %s", c.rpc, method.Input().FullName(), want)
	}
	if want := c.file.Package().Append(c.output); method.Output().FullName() != want {
		t.Errorf("%s returns %s, want %s", c.rpc, method.Output().FullName(), want)
	}
	if method.IsStreamingServer() != c.stream {
		t.Errorf("%s streams its responses: %t, want %t", c.rpc, method.IsStreamingServer(), c.stream)
	}
	if method.IsStreamingClient() {
		t.Errorf("%s streams its requests, want a unary request", c.rpc)
	}
}

// checkEnum asserts that the enum named name in file has each value of want, by name and by number.
func checkEnum(t *testing.T, file protoreflect.FileDescriptor, name protoreflect.Name,
	want map[protoreflect.Name]protoreflect.EnumNumber,
) {
	t.Helper()
	enum := file.Enums().ByName(name)
	if enum == nil {
		t.Fatalf("%s declares no enum %s", file.Path(), name)
	}
	for value, number := range want {
		v := enum.Values().ByName(value)
		switch {
		case v == nil:
			t.Errorf("enum %s has no value %s", name, value)
		case v.Number() != number:
			t.Errorf("enum %s value %s is %d, want %d", name, value, v.Number(), number)
		}
	}
}

// TestClientInboxProtoSurface reads the generated descriptors of the client inbox protocol, the orrery.v1 files whose
// messages it uses and the engine copy, and asserts the services, calls, messages, fields and enum values the protocol
// names.
func TestClientInboxProtoSurface(t *testing.T) {
	t.Parallel()
	inbox := orreryv1.File_orrery_v1_inbox_proto
	engine := enginev1.File_orrery_engine_v1_inbox_proto
	orrery := orreryv1.File_orrery_v1_orrery_proto
	epics := orreryv1.File_orrery_v1_epics_proto
	designs := orreryv1.File_orrery_v1_designs_proto
	contracts := orreryv1.File_orrery_v1_contracts_proto

	calls := []call{
		{"orrery.v1 Devices.Register is a unary call", inbox, "Devices", "Register",
			"DevicesRegisterRequest", "DevicesRegisterResponse", false},
		{"orrery.v1 Inbox.Take is a server stream", inbox, "Inbox", "Take",
			"InboxTakeRequest", "InboxTakeResponse", true},
		{"orrery.v1 Inbox.Ack is a unary call", inbox, "Inbox", "Ack",
			"InboxAckRequest", "InboxAckResponse", false},
		{"orrery.v1 Inbox.Send is a unary call", inbox, "Inbox", "Send",
			"InboxSendRequest", "InboxSendResponse", false},
		{"orrery.v1 Inbox.List is a unary call", inbox, "Inbox", "List",
			"InboxListRequest", "InboxListResponse", false},
		{"orrery.engine.v1 Devices.Register is a unary call", engine, "Devices", "Register",
			"DevicesRegisterRequest", "DevicesRegisterResponse", false},
		{"orrery.engine.v1 Inbox.Take is a server stream", engine, "Inbox", "Take",
			"InboxTakeRequest", "InboxTakeResponse", true},
		{"orrery.engine.v1 Inbox.Ack is a unary call", engine, "Inbox", "Ack",
			"InboxAckRequest", "InboxAckResponse", false},
		{"orrery.engine.v1 Inbox.Send is a unary call", engine, "Inbox", "Send",
			"InboxSendRequest", "InboxSendResponse", false},
		{"orrery.engine.v1 Inbox.List is a unary call", engine, "Inbox", "List",
			"InboxListRequest", "InboxListResponse", false},
	}
	for _, c := range calls {
		t.Run(c.label, func(t *testing.T) {
			t.Parallel()
			checkCall(t, c)
		})
	}

	messages := []message{
		{"orrery.v1 Device has its fields", inbox, "Device", map[protoreflect.Name]protoreflect.FieldNumber{
			"id": 1, "user": 2, "kind": 3, "name": 4, "created": 5, "last_seen": 6, "push": 7,
		}},
		{"orrery.v1 Alert has its fields", inbox, "Alert", map[protoreflect.Name]protoreflect.FieldNumber{
			"id": 1, "key": 2, "state": 3, "title": 4, "body": 5, "block": 6, "message": 7, "time": 8, "quiet": 9,
			"seen": 10,
		}},
		{"orrery.v1 AlertCleared has its fields", inbox, "AlertCleared", map[protoreflect.Name]protoreflect.FieldNumber{
			"id": 1, "reason": 2, "seen": 3,
		}},
		{"orrery.v1 AlertAck has its fields", inbox, "AlertAck", map[protoreflect.Name]protoreflect.FieldNumber{
			"alert_id": 1, "state": 2, "time": 3,
		}},
		{
			"orrery.v1 ClientMessage has its fields",
			inbox,
			"ClientMessage",
			map[protoreflect.Name]protoreflect.FieldNumber{
				"id": 1, "device_seq": 2, "composed": 3,
			},
		},
		{
			"orrery.v1 MessageReceipt has its fields",
			inbox,
			"MessageReceipt",
			map[protoreflect.Name]protoreflect.FieldNumber{
				"id": 1, "state": 2, "at": 3, "code": 4, "reason": 5, "queued": 6,
			},
		},
		{
			"orrery.v1 ConversationAck has its fields",
			inbox,
			"ConversationAck",
			map[protoreflect.Name]protoreflect.FieldNumber{
				"pane": 1, "host": 2, "session": 3, "transcript": 4, "seq": 5,
			},
		},
		{
			"orrery.v1 InboxTakeRequest has its fields",
			inbox,
			"InboxTakeRequest",
			map[protoreflect.Name]protoreflect.FieldNumber{
				"after": 1,
			},
		},
		{
			"orrery.v1 InboxTakeResponse has its fields",
			inbox,
			"InboxTakeResponse",
			map[protoreflect.Name]protoreflect.FieldNumber{
				"seq": 1,
			},
		},
		{
			"orrery.v1 InboxAckRequest has its fields",
			inbox,
			"InboxAckRequest",
			map[protoreflect.Name]protoreflect.FieldNumber{
				"through": 1, "alerts": 2, "conversations": 3,
			},
		},
		{"orrery.v1 InboxAckResponse exists", inbox, "InboxAckResponse", nil},
		{
			"orrery.v1 InboxSendRequest has its fields",
			inbox,
			"InboxSendRequest",
			map[protoreflect.Name]protoreflect.FieldNumber{
				"message": 1,
			},
		},
		{
			"orrery.v1 InboxSendResponse has its fields",
			inbox,
			"InboxSendResponse",
			map[protoreflect.Name]protoreflect.FieldNumber{
				"receipt": 1,
			},
		},
		{"orrery.v1 InboxListRequest exists", inbox, "InboxListRequest", nil},
		{
			"orrery.v1 InboxListResponse has its fields",
			inbox,
			"InboxListResponse",
			map[protoreflect.Name]protoreflect.FieldNumber{
				"alerts": 1,
			},
		},
		{
			"orrery.v1 DevicesRegisterRequest has its fields",
			inbox,
			"DevicesRegisterRequest",
			map[protoreflect.Name]protoreflect.FieldNumber{
				"id": 1, "kind": 2, "name": 3, "push": 4,
			},
		},
		{
			"orrery.v1 DevicesRegisterResponse has its fields",
			inbox,
			"DevicesRegisterResponse",
			map[protoreflect.Name]protoreflect.FieldNumber{
				"device": 1,
			},
		},
	}
	for _, m := range messages {
		t.Run(m.label, func(t *testing.T) {
			t.Parallel()
			checkFields(t, findMessage(t, m.file, m.name), m.fields)
		})
	}

	t.Run("orrery.v1 ClientMessage body is one of the eight request messages", func(t *testing.T) {
		t.Parallel()
		checkOneof(t, findMessage(t, inbox, "ClientMessage"), "body", []protoreflect.Name{
			"say", "answer", "send_text", "send_keys", "epic_answer", "design_answer", "design_say", "contract_answer",
		})
	})

	bodies := []body{
		{"say", "SayRequest", orrery, "Control", "Say"},
		{"answer", "AnswerRequest", orrery, "Control", "Answer"},
		{"send_text", "SendTextRequest", orrery, "Panes", "SendText"},
		{"send_keys", "SendKeysRequest", orrery, "Panes", "SendKeys"},
	}
	for _, b := range bodies {
		t.Run("orrery.v1 ClientMessage body "+string(b.field)+" is the request its call takes", func(t *testing.T) {
			t.Parallel()
			want := protoreflect.FullName("orrery.v1").Append(b.request)
			field := findField(t, findMessage(t, inbox, "ClientMessage"), b.field)
			if field.Message() == nil || field.Message().FullName() != want {
				t.Errorf("ClientMessage.%s holds %v, want message %s", b.field, field.Message(), want)
			}
			method := b.file.Services().ByName(b.service).Methods().ByName(b.rpc)
			if method.Input().FullName() != want {
				t.Errorf("%s.%s takes %s, want %s", b.service, b.rpc, method.Input().FullName(), want)
			}
		})
	}

	// The calls of these four bodies are removed, so each is checked by its request message alone: the body holds it,
	// and the file that defines it still names it.
	removed := []body{
		{field: "epic_answer", request: "EpicsAnswerRequest", file: epics},
		{field: "design_answer", request: "DesignsAnswerRequest", file: designs},
		{field: "design_say", request: "DesignsSayRequest", file: designs},
		{field: "contract_answer", request: "ContractsAnswerRequest", file: contracts},
	}
	for _, b := range removed {
		name := "orrery.v1 ClientMessage body " + string(b.field) + " is its request message, with no call"
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			want := protoreflect.FullName("orrery.v1").Append(b.request)
			field := findField(t, findMessage(t, inbox, "ClientMessage"), b.field)
			if field.Message() == nil || field.Message().FullName() != want {
				t.Errorf("ClientMessage.%s holds %v, want message %s", b.field, field.Message(), want)
			}
			if got := findMessage(t, b.file, b.request).FullName(); got != want {
				t.Errorf("%s is defined as %s, want %s", b.request, got, want)
			}
		})
	}

	t.Run("orrery.v1 InboxTakeResponse item is one of alert, cleared, receipt and none", func(t *testing.T) {
		t.Parallel()
		checkOneof(t, findMessage(t, inbox, "InboxTakeResponse"), "item", []protoreflect.Name{
			"alert", "cleared", "receipt", "none",
		})
	})

	for _, name := range []protoreflect.Name{"DevicesRegisterRequest", "InboxTakeRequest", "InboxAckRequest",
		"InboxSendRequest", "InboxListRequest",
	} {
		t.Run("orrery.engine.v1 "+string(name)+" carries login, device and the orrery.v1 request", func(t *testing.T) {
			t.Parallel()
			msg := findMessage(t, engine, name)
			checkFields(t, msg, map[protoreflect.Name]protoreflect.FieldNumber{"login": 1, "device": 2, "request": 3})
			if kind := findField(t, msg, "login").Kind(); kind != protoreflect.StringKind {
				t.Errorf("%s.login is %v, want a string", name, kind)
			}
			if kind := findField(t, msg, "device").Kind(); kind != protoreflect.StringKind {
				t.Errorf("%s.device is %v, want a string", name, kind)
			}
			checkMessageType(t, msg, "request", protoreflect.FullName("orrery.v1."+string(name)))
		})
	}

	for _, name := range []protoreflect.Name{"DevicesRegisterResponse", "InboxTakeResponse", "InboxAckResponse",
		"InboxSendResponse", "InboxListResponse",
	} {
		t.Run("orrery.engine.v1 "+string(name)+" carries the orrery.v1 response as field 1", func(t *testing.T) {
			t.Parallel()
			msg := findMessage(t, engine, name)
			checkFields(t, msg, map[protoreflect.Name]protoreflect.FieldNumber{"response": 1})
			checkMessageType(t, msg, "response", protoreflect.FullName("orrery.v1."+string(name)))
		})
	}

	t.Run("orrery.v1 DeviceKind has UNSPECIFIED, WEB and ANDROID", func(t *testing.T) {
		t.Parallel()
		checkEnum(t, inbox, "DeviceKind", map[protoreflect.Name]protoreflect.EnumNumber{
			"DEVICE_KIND_UNSPECIFIED": 0, "DEVICE_KIND_WEB": 1, "DEVICE_KIND_ANDROID": 2,
		})
	})
	t.Run("orrery.v1 AlertAckState has UNSPECIFIED, DELIVERED and SEEN", func(t *testing.T) {
		t.Parallel()
		checkEnum(t, inbox, "AlertAckState", map[protoreflect.Name]protoreflect.EnumNumber{
			"ALERT_ACK_STATE_UNSPECIFIED": 0, "ALERT_ACK_STATE_DELIVERED": 1, "ALERT_ACK_STATE_SEEN": 2,
		})
	})
	t.Run("orrery.v1 ReceiptState has UNSPECIFIED, SENT, DELIVERED and FAILED", func(t *testing.T) {
		t.Parallel()
		checkEnum(t, inbox, "ReceiptState", map[protoreflect.Name]protoreflect.EnumNumber{
			"RECEIPT_STATE_UNSPECIFIED": 0, "RECEIPT_STATE_SENT": 1, "RECEIPT_STATE_DELIVERED": 2,
			"RECEIPT_STATE_FAILED": 3,
		})
	})

	t.Run("orrery.v1 ConversationItem keeps sender as field 11", func(t *testing.T) {
		t.Parallel()
		checkFields(t, findMessage(t, orrery, "ConversationItem"), map[protoreflect.Name]protoreflect.FieldNumber{
			"sender": 11,
		})
	})
	t.Run("orrery.v1 ConversationItem message is a string at field 22", func(t *testing.T) {
		t.Parallel()
		msg := findMessage(t, orrery, "ConversationItem")
		checkFields(t, msg, map[protoreflect.Name]protoreflect.FieldNumber{"message": 22})
		if kind := findField(t, msg, "message").Kind(); kind != protoreflect.StringKind {
			t.Errorf("ConversationItem.message is %v, want a string", kind)
		}
	})
	t.Run("orrery.v1 PresenceReportRequest foreground is a bool at field 5", func(t *testing.T) {
		t.Parallel()
		msg := findMessage(t, orrery, "PresenceReportRequest")
		checkFields(t, msg, map[protoreflect.Name]protoreflect.FieldNumber{"foreground": 5})
		if kind := findField(t, msg, "foreground").Kind(); kind != protoreflect.BoolKind {
			t.Errorf("PresenceReportRequest.foreground is %v, want a bool", kind)
		}
	})
}
