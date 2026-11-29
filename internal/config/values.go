package config

import (
	"encoding/json/v2"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Error is one problem of the file, at the key it names.
type Error struct {
	// Path is a JSON pointer, as /stages/1/role.
	Path string
	// Line is the line of the key in the file, when it is known.
	Line int
	Msg  string
}

func (e *Error) Error() string {
	if e.Path == "" {
		return e.Msg
	}
	return Display(e.Path) + ": " + e.Msg
}

// Errors are the problems of a file, in the order of the checks.
type Errors []*Error

func (es Errors) Error() string {
	s := make([]string, len(es))
	for i, e := range es {
		s[i] = e.Error()
	}
	return strings.Join(s, "\n")
}

// Display writes a JSON pointer as a path of keys, as stages[1].role.
func Display(ptr string) string {
	var b strings.Builder
	for _, seg := range strings.Split(strings.TrimPrefix(ptr, "/"), "/") {
		seg = unescape(seg)
		switch {
		case seg != "" && strings.Trim(seg, "0123456789") == "":
			b.WriteString("[" + seg + "]")
		case seg == "" || strings.ContainsAny(seg, ".[]\" "):
			if b.Len() > 0 {
				b.WriteString("[" + strconv.Quote(seg) + "]")
			} else {
				b.WriteString(strconv.Quote(seg))
			}
		default:
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(seg)
		}
	}
	return b.String()
}

func unescape(seg string) string {
	return strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")
}

// pointer joins keys into a JSON pointer.
func pointer(keys ...any) string {
	var b strings.Builder
	for _, k := range keys {
		b.WriteByte('/')
		switch k := k.(type) {
		case int:
			b.WriteString(strconv.Itoa(k))
		case string:
			b.WriteString(strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1"))
		}
	}
	return b.String()
}

// valueError is a value that its type does not take, with a message for
// the person who wrote it.
type valueError struct{ msg string }

func (e *valueError) Error() string { return e.msg }

// Duration is a length of time, written as 90s, 30m, or 2h.
type Duration time.Duration

// UnmarshalJSON reads a duration from text.
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return &valueError{"must be a duration, as 90s, 30m, or 2h"}
	}
	v, err := time.ParseDuration(s)
	if err != nil || v <= 0 {
		return &valueError{fmt.Sprintf("%q is not a duration, as 90s, 30m, or 2h", s)}
	}
	*d = Duration(v)
	return nil
}

// MarshalJSON writes the duration as text.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

// Tokens is a number of tokens, written as a number or with k, M, or G, as
// 500k or 20M.
type Tokens int64

// UnmarshalJSON reads a number of tokens.
func (t *Tokens) UnmarshalJSON(b []byte) error {
	const msg = "must be a number of tokens, as 500k, 20M, or 20000000"
	var n float64
	if json.Unmarshal(b, &n) == nil {
		if n <= 0 || n != math.Trunc(n) {
			return &valueError{msg}
		}
		*t = Tokens(n)
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return &valueError{msg}
	}
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "k"), strings.HasSuffix(s, "K"):
		mult = 1e3
	case strings.HasSuffix(s, "M"):
		mult = 1e6
	case strings.HasSuffix(s, "G"):
		mult = 1e9
	}
	if mult > 1 {
		s = s[:len(s)-1]
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 || math.IsInf(v, 0) || v*mult != math.Trunc(v*mult) {
		return &valueError{msg}
	}
	*t = Tokens(v * mult)
	return nil
}

// Value is a value of a variable: text, or the name of a secret.
type Value struct {
	Text   string
	Secret string
}

// UnmarshalJSON reads text, a number, true or false, or {secret: <name>}.
func (v *Value) UnmarshalJSON(b []byte) error {
	const msg = "must be text, or {secret: <name>}"
	var raw any
	if err := json.Unmarshal(b, &raw); err != nil {
		return &valueError{msg}
	}
	switch r := raw.(type) {
	case string:
		v.Text = r
	case float64:
		v.Text = strconv.FormatFloat(r, 'f', -1, 64)
	case bool:
		v.Text = strconv.FormatBool(r)
	case map[string]any:
		s, ok := r["secret"].(string)
		if !ok || len(r) != 1 {
			return &valueError{msg}
		}
		v.Secret = s
	default:
		return &valueError{msg}
	}
	return nil
}

// MarshalJSON writes the value as it is read.
func (v Value) MarshalJSON() ([]byte, error) {
	if v.Secret != "" {
		return json.Marshal(map[string]string{"secret": v.Secret})
	}
	return json.Marshal(v.Text)
}
