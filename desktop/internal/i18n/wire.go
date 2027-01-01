package i18n

import (
	"encoding/json"
	"strings"
)

// Only marked arguments are messages. Names and paths remain literal even if
// they look like a message ID.
type Message string

type argument struct {
	Text   string `json:"text,omitempty"`
	Number *int64 `json:"number,omitempty"`
	Nested bool   `json:"nested,omitempty"`
}

const prefix = "fk:"

// Wire keeps the common no-argument case comparable without parsing JSON.
func Wire(key string, args ...any) string {
	if len(args) == 0 {
		return prefix + key
	}
	values := make([]argument, len(args))
	for i, arg := range args {
		switch v := arg.(type) {
		case string:
			values[i].Text = v
		case Message:
			values[i] = argument{Text: string(v), Nested: true}
		case error:
			values[i] = argument{Text: v.Error(), Nested: true}
		case int:
			n := int64(v)
			values[i].Number = &n
		case int32:
			n := int64(v)
			values[i].Number = &n
		case int64:
			values[i].Number = &v
		default:
			panic("unsupported message argument for " + key)
		}
	}
	data, _ := json.Marshal(values)
	return prefix + key + ":" + string(data)
}

type messageError struct {
	value string
	cause error
}

func (e *messageError) Error() string { return e.value }
func (e *messageError) Unwrap() error { return e.cause }

func Error(key string, args ...any) error {
	e := &messageError{value: Wire(key, args...)}
	if len(args) > 0 {
		e.cause, _ = args[len(args)-1].(error)
	}
	return e
}

func StringArg(value, key string) (string, bool) {
	data, ok := strings.CutPrefix(value, prefix+key+":")
	var args []argument
	if !ok || json.Unmarshal([]byte(data), &args) != nil || len(args) != 1 || args[0].Nested || args[0].Number != nil {
		return "", false
	}
	return args[0].Text, true
}

func Display(value string) string { return render(Language(), value, 0) }

func render(locale Locale, value string, depth int) string {
	body, ok := strings.CutPrefix(value, prefix)
	if !ok || depth >= 8 {
		return value
	}
	key, data, formatted := strings.Cut(body, ":")
	format, known := en[key]
	if !known {
		return value
	}
	if !formatted {
		return locale.Text(key)
	}
	var values []argument
	if json.Unmarshal([]byte(data), &values) != nil || len(values) != strings.Count(strings.ReplaceAll(format, "%%", ""), "%") {
		return value
	}
	args := make([]any, len(values))
	for i, arg := range values {
		switch {
		case arg.Number != nil:
			args[i] = *arg.Number
		case arg.Nested:
			args[i] = render(locale, arg.Text, depth+1)
		default:
			args[i] = arg.Text
		}
	}
	return locale.Text(key, args...)
}
