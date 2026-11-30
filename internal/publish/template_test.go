package publish

import (
	"slices"
	"testing"
)

const pullTemplate = "<!-- Read CONTRIBUTING.md\nfirst. -->\r\n## What\r\n\r\n## Why\n\n```sh\n# not a heading\n```\n\n- [ ] I ran the tests\n* [x] It is small\n"

func TestUnfilled(t *testing.T) {
	for _, tt := range []struct {
		text string
		want []string
	}{
		{"## What\nit\n## Why\nso\n- [x] I ran the tests\n- [ ] It is small\n", nil},
		{"## Why\nso\n## What\nit\n- [x] I ran the tests\n- [ ] It is small\n", []string{`the heading "## Why"`}},
		{"## What\nit\n## More\n## Why\n- [X] I ran the tests\n", []string{`the checkbox "It is small"`}},
		{"it", []string{`the heading "## What"`, `the heading "## Why"`, `the checkbox "I ran the tests"`, `the checkbox "It is small"`}},
		{"```\n## What\n```\n## Why\n- [ ] I ran the tests\n- [ ] It is small\n", []string{`the heading "## What"`}},
	} {
		if got := Unfilled(pullTemplate, tt.text); !slices.Equal(got, tt.want) {
			t.Errorf("%q lacks %q, want %q", tt.text, got, tt.want)
		}
	}
	if got := Unfilled("Say what you did.", ""); len(got) != 0 {
		t.Errorf("a template without a frame: %q", got)
	}
}

func TestWithoutComments(t *testing.T) {
	if got := WithoutComments("<!-- a\nb -->\n## What\n\n<!-- c -->\n\nit\n"); got != "## What\n\nit" {
		t.Errorf("got %q", got)
	}
	if lines := Lines(pullTemplate); !lines["## What"] || !lines["- [ ] I ran the tests"] || lines[""] {
		t.Errorf("lines %v", lines)
	}
}
