package enginehost

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/joshsymonds/orrery/internal/redact"
)

func safeText(text string) string { return redact.SignalText(text) }

func safeArgv(argv []string) []string { return redact.Argv(argv) }

// sanitize works on a detached projection, including nested maps, process names,
// explanations and unknown/missing reasons, never a holder or execution argv.
func sanitize(message proto.Message) {
	msg := message.ProtoReflect()
	msg.SetUnknown(nil)
	msg.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		switch {
		case field.IsMap():
			cleanMap(value.Map(), field)
		case field.IsList():
			cleanList(value.List(), field)
		case field.Message() != nil:
			sanitize(value.Message().Interface())
		case field.Kind() == protoreflect.StringKind:
			msg.Set(field, protoreflect.ValueOfString(safeText(value.String())))
		}
		return true
	})
}

func cleanMap(values protoreflect.Map, field protoreflect.FieldDescriptor) {
	values.Range(func(key protoreflect.MapKey, value protoreflect.Value) bool {
		if safeText(key.String()) != key.String() {
			values.Clear(key)
		} else if field.MapValue().Kind() == protoreflect.StringKind {
			values.Set(key, protoreflect.ValueOfString(safeText(value.String())))
		}
		return true
	})
}

func cleanList(list protoreflect.List, field protoreflect.FieldDescriptor) {
	if field.Name() == "argv" {
		argv := make([]string, list.Len())
		for i := range argv {
			argv[i] = list.Get(i).String()
		}
		for i, arg := range safeArgv(argv) {
			list.Set(i, protoreflect.ValueOfString(arg))
		}
		return
	}
	for i := range list.Len() {
		if field.Message() != nil {
			sanitize(list.Get(i).Message().Interface())
		} else if field.Kind() == protoreflect.StringKind {
			list.Set(i, protoreflect.ValueOfString(safeText(list.Get(i).String())))
		}
	}
}
