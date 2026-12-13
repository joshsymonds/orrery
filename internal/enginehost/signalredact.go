package enginehost

import (
	"regexp"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/joshsymonds/orrery/internal/redact"
)

const masked = "[redacted]"

const valueName = `(?i)(?:[\w.-]*[_-])?(?:token|password|passwd|secret|api[_-]?key|access[_-]?key|credentials?|authorization|auth|private[_-]?key)`

var (
	// Keep a quoted HTTP header separate from the rest of a shell line: the
	// general text redactor deliberately consumes everything to the newline.
	scriptHeader = regexp.MustCompile(
		`(?i)(?:'(?:(?:proxy-)?authorization|x-api-key):[^'\r\n]*'|"(?:(?:proxy-)?authorization|x-api-key):[^"\r\n]*")`,
	)
	secretValue = regexp.MustCompile(
		`(?i)((?:\b` + valueName + `|(?:^|\s)(?:-u|--user))["']?(?:[ \t]*[=:]\s*|[ \t]+)(?:(?:bearer|basic)\s+)?)` +
			`(?:"(?:[^"\\]|\\.)*"|'[^']*'|[^\s;&|"']+)`,
	)
	secretFlag = regexp.MustCompile(
		`(?i)(?:^|\s)(?:--?` + valueName + `|` + valueName + `\s*[:=]|-u|--user|bearer|basic)\s*$`,
	)
	urlPassword = regexp.MustCompile(`(://[^\s/:]+:)[^\s@]+@`)
	bearerValue = regexp.MustCompile(`(?i)(\b(?:bearer|basic)\s+)[^\s;|&"']+`)
)

func safeArgument(arg string) string {
	headers := scriptHeader.FindAllStringIndex(arg, -1)
	if len(headers) == 0 || strings.Contains(arg, "PRIVATE KEY") {
		return safeText(arg)
	}
	var out strings.Builder
	offset := 0
	for _, span := range headers {
		out.WriteString(safeText(arg[offset:span[0]]))
		out.WriteByte(arg[span[0]])
		out.WriteString(redact.Text(arg[span[0]+1 : span[1]-1]))
		out.WriteByte(arg[span[1]-1])
		offset = span[1]
	}
	out.WriteString(safeText(arg[offset:]))
	return out.String()
}

func safeText(text string) string {
	text = redact.Text(text)
	text = urlPassword.ReplaceAllString(text, "${1}"+masked+"@")
	text = bearerValue.ReplaceAllString(text, "${1}"+masked)
	return secretValue.ReplaceAllString(text, "${1}"+masked)
}

// Process complete arguments, before clipping script text or splitting a page.
// A credential can occupy the next word, or the word after an auth scheme.
func safeArgv(argv []string) []string {
	out := make([]string, len(argv))
	hide := false
	for i, arg := range argv {
		value := strings.TrimSpace(arg)
		switch {
		case hide && (value == "=" || value == ":" || strings.EqualFold(value, "bearer") || strings.EqualFold(value, "basic")):
			out[i] = arg
		case hide:
			out[i] = masked
			hide = false
		case strings.EqualFold(value, "Authorization:") || strings.EqualFold(value, "X-API-Key:") || strings.EqualFold(value, "Proxy-Authorization:"):
			out[i] = arg
			hide = true
		default:
			out[i] = safeArgument(arg)
			hide = secretFlag.MatchString(value)
		}
	}
	return out
}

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
