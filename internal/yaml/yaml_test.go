package yaml

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

// jsonOf parses src and gives its value as JSON, or the error.
func jsonOf(t *testing.T, src string) (string, error) {
	t.Helper()
	n, err := Parse([]byte(src))
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(n.Value())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b), nil
}

var parseCases = []struct {
	name, src, want string
}{
	{"empty", "", "null"},
	{"comments only", "# a\n\n  # b\n", "null"},
	{"document start", "---\na: 1\n", `{"a":1}`},
	{"scalar document", "hello\n", `"hello"`},
	{"mapping", "a: 1\nb: two\n", `{"a":1,"b":"two"}`},
	{"nested", "a:\n  b:\n    c: d\n  e: f\ng: h\n", `{"a":{"b":{"c":"d"},"e":"f"},"g":"h"}`},
	{"null values", "a:\nb: ~\nc: null\nd: Null\n", `{"a":null,"b":null,"c":null,"d":null}`},
	{"sequence", "- a\n- b\n", `["a","b"]`},
	{"compact sequence", "a:\n- x\n- y\nb: 1\n", `{"a":["x","y"],"b":1}`},
	{"indented sequence", "a:\n  - x\n  - y\nb: 1\n", `{"a":["x","y"],"b":1}`},
	{"sequence of mappings", "- name: a\n  queue: b\n- name: c\n", `[{"name":"a","queue":"b"},{"name":"c"}]`},
	{"nested sequences", "- - a\n  - b\n- c\n", `[["a","b"],"c"]`},
	{"item on next line", "-\n  a: 1\n-\n", `[{"a":1},null]`},
	{"flow sequence", "a: [x, 'y', \"z\", 1]\n", `{"a":["x","y","z",1]}`},
	{"flow mapping", "a: {b: 1, c: [d, e], f: {g: h}}\n", `{"a":{"b":1,"c":["d","e"],"f":{"g":"h"}}}`},
	{"flow trailing comma", "a: [x, y,]\nb: {c: 1,}\n", `{"a":["x","y"],"b":{"c":1}}`},
	{"flow empty", "a: []\nb: {}\n", `{"a":[],"b":{}}`},
	{"flow over lines", "- {name: plan_review, queue: plan_review,\n   pass: ready, fail: inbox}   # done\n- {a: b}\n",
		`[{"fail":"inbox","name":"plan_review","pass":"ready","queue":"plan_review"},{"a":"b"}]`},
	{"flow with comments", "a: [x, # one\n  y]\n", `{"a":["x","y"]}`},
	{"flow null value", "a: {b: , c: 1}\n", `{"a":{"b":null,"c":1}}`},
	{"flow url", "a: {url: https://x.example/a/b}\n", `{"a":{"url":"https://x.example/a/b"}}`},
	{"flow quoted question mark", "a: {url: 'https://x.example/a?b=c'}\n", `{"a":{"url":"https://x.example/a?b=c"}}`},
	{"block question mark", "a: x?y\n", `{"a":"x?y"}`},
	{"flow json style", `{"a":1,"b":[true,null]}`, `{"a":1,"b":[true,null]}`},
	{"plain with colon", "url: https://github.com/acme/app.git\n", `{"url":"https://github.com/acme/app.git"}`},
	{"plain with hash", "a: b#c\n", `{"a":"b#c"}`},
	{"comment after value", "a: b # c\n", `{"a":"b"}`},
	{"comment makes null", "color: #e2e2e2\n", `{"color":null}`},
	{"quoted hash", "color: \"#e2e2e2\"\n", `{"color":"#e2e2e2"}`},
	{"plain over lines", "a: one\n  two\n\n  three\nb: 1\n", `{"a":"one two\nthree","b":1}`},
	{"single quoted", "a: 'it''s'\n", `{"a":"it's"}`},
	{"single quoted regexp", `a: '^[a-z0-9/]+: .+$'` + "\n", `{"a":"^[a-z0-9/]+: .+$"}`},
	{"double quoted escapes", `a: "t\tn\n\"q\" \\ \x41 \u00e9 \U0001F600"` + "\n", `{"a":"t\tn\n\"q\" \\ A é 😀"}`},
	{"double quoted lines", "a: \"one\n  two\n\n  three\"\n", `{"a":"one two\nthree"}`},
	{"double quoted escaped break", "a: \"one\\\n  two\"\n", `{"a":"onetwo"}`},
	{"quoted keys", "\"a b\": 1\n'c': 2\n", `{"a b":1,"c":2}`},
	{"key with spaces", "a b: 1\n", `{"a b":1}`},
	{"literal", "a: |\n  one\n    two\n\n  three\nb: 1\n", `{"a":"one\n  two\n\nthree\n","b":1}`},
	{"literal strip", "a: |-\n  one\n\n", `{"a":"one"}`},
	{"literal keep", "a: |+\n  one\n\n", `{"a":"one\n\n"}`},
	{"literal indent", "a: |2\n    one\n  two\n", `{"a":"  one\ntwo\n"}`},
	{"literal comment line", "a: |\n  # not a comment\n", `{"a":"# not a comment\n"}`},
	{"literal header comment", "a: | # c\n  x\n", `{"a":"x\n"}`},
	{"folded", "a: >\n  one\n  two\n\n  three\n    more\n  four\n", `{"a":"one two\nthree\n  more\nfour\n"}`},
	{"folded strip", "a: >-\n  one\n  two\n", `{"a":"one two"}`},
	{"empty literal", "a: |\nb: 1\n", `{"a":"","b":1}`},
	{"in sequence", "- |\n  x\n- y\n", `["x\n","y"]`},
	{"crlf", "a: 1\r\nb:\r\n  - c\r\n", `{"a":1,"b":["c"]}`},
	{"bom", "\ufeffa: 1\n", `{"a":1}`},
	{"tab after colon", "a:\tb\n", `{"a":"b"}`},
	{"tab after spaces in blank line", "a: 1\n  \t\n  \t# c\nb: 2\n", `{"a":1,"b":2}`},
	{"tab in flow", "a: [1,\n\t2]\n", `{"a":[1,2]}`},
	{"no final newline", "a: 1", `{"a":1}`},
	{"deep then out", "a:\n  b:\n    - c: 1\n      d: 2\ne: 3\n", `{"a":{"b":[{"c":1,"d":2}]},"e":3}`},
	{"dash value", "a: -foo\nb: -1\n", `{"a":"-foo","b":-1}`},
	{"argv", "check: [make, test]\nsetup: [sh, -c, 'npm ci && npm test']\n", `{"check":["make","test"],"setup":["sh","-c","npm ci \u0026\u0026 npm test"]}`},
}

func TestParse(t *testing.T) {
	for _, c := range parseCases {
		t.Run(c.name, func(t *testing.T) {
			got, err := jsonOf(t, c.src)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

func TestResolve(t *testing.T) {
	cases := []struct {
		src  string
		want any
	}{
		{"~", nil},
		{"true", true},
		{"False", false},
		{"TRUE", true},
		{"yes", "yes"},
		{"no", "no"},
		{"on", "on"},
		{"20M", "20M"},
		{"2h", "2h"},
		{"123", int64(123)},
		{"-5", int64(-5)},
		{"+7", int64(7)},
		{"1_000", int64(1000)},
		{"0x1f", int64(31)},
		{"0o17", int64(15)},
		{"1.5", 1.5},
		{"1e3", 1000.0},
		{".5", 0.5},
		{"1.2.3", "1.2.3"},
		{"0.0.1", "0.0.1"},
		{"v1", "v1"},
		{".inf", math.Inf(1)},
	}
	for _, c := range cases {
		n, err := Parse([]byte("a: " + c.src + "\n"))
		if err != nil {
			t.Fatalf("%s: %v", c.src, err)
		}
		got := n.Value().(map[string]any)["a"]
		if got != c.want {
			t.Errorf("%s: got %#v, want %#v", c.src, got, c.want)
		}
	}
	n, err := Parse([]byte("a: '123'\nb: \"true\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m := n.Value().(map[string]any); m["a"] != "123" || m["b"] != "true" {
		t.Errorf("a quoted scalar is text: %#v", m)
	}
}

var errorCases = []struct {
	name, src string
	line      int
	msg       string
}{
	{"tab indent", "a:\n\tb: 1\n", 2, "tab at the start"},
	{"tab after spaces", "a:\n  b: 1\n  \tc: 2\n", 3, "tab in the indentation"},
	{"tab blank line", "a: 1\n\t\nb: 2\n", 2, "tab at the start"},
	{"tab in literal", "a: |\n  x\n\t\nb: 1\n", 3, "tab at the start"},
	{"question mark in flow", "a: {b: x?y}\n", 1, "quote the value"},
	{"anchor", "a: &x 1\n", 1, "anchor"},
	{"alias", "a: 1\nb: *x\n", 2, "alias"},
	{"tag", "a: !!str 1\n", 1, "tag"},
	{"merge key", "a:\n  <<: {b: 1}\n", 2, "merge key"},
	{"complex key", "? a\n: b\n", 1, "complex key"},
	{"duplicate", "a: 1\nb: 2\na: 3\n", 3, `the key "a" is already at line 1`},
	{"duplicate flow", "a: {b: 1, b: 2}\n", 1, `the key "b" is already at line 1`},
	{"second document", "a: 1\n---\nb: 2\n", 2, "second document"},
	{"bad indentation", "a:\n  b: 1\n c: 2\n", 3, "unexpected indentation"},
	{"over-indented", "a: 1\n  b: 2\n", 2, "colon and a space"},
	{"value with colon", "a: b: c\n", 1, "colon and a space"},
	{"dash value", "a: - b\n", 1, "cannot start a plain value"},
	{"unclosed quote", "a: 'b\nc: d\n", 1, "closing quote"},
	{"unclosed flow", "a: [b, c\n", 1, "closing"},
	{"text after flow", "a: [b] c\n", 1, "unexpected"},
	{"text after quote", "a: 'b' c\n", 1, "unexpected"},
	{"pair in flow sequence", "a: [b: c]\n", 1, "write it as { }"},
	{"item after mapping", "a: 1\n- b\n", 2, "unexpected content"},
	{"mapping after item", "- a\nb: 1\n", 2, "unexpected content"},
	{"bad escape", `a: "\q"` + "\n", 1, "escape"},
	{"reserved", "a: @b\n", 1, "cannot start a plain value"},
}

func TestErrors(t *testing.T) {
	for _, c := range errorCases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse([]byte(c.src))
			e, ok := err.(*Error)
			if !ok {
				t.Fatalf("got %v, want an *Error", err)
			}
			if e.Line != c.line || !strings.Contains(e.Msg, c.msg) {
				t.Errorf("got line %d %q, want line %d with %q", e.Line, e.Msg, c.line, c.msg)
			}
		})
	}
}

func TestLineAt(t *testing.T) {
	src := "version: 1\nstages:\n  - {name: plan,\n     pass: x}\n  - name: dev\n    role:\n      deep: 1\nrepos:\n  app:\n    url: u\n"
	n, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]int{
		"":                     1,
		"/version":             1,
		"/stages":              2,
		"/stages/0":            3,
		"/stages/0/pass":       4,
		"/stages/1/name":       5,
		"/stages/1/role":       6,
		"/stages/1/role/deep":  7,
		"/stages/1/role/other": 6,
		"/stages/9":            2,
		"/repos/app/url":       10,
		"/repos/none/url":      8,
	}
	for ptr, want := range cases {
		if got := n.LineAt(ptr); got != want {
			t.Errorf("LineAt(%q) = %d, want %d", ptr, got, want)
		}
	}
}
