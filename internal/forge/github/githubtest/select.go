package githubtest

import (
	"fmt"
	"strings"
)

// field is a field that a query selects, or a fragment for a type.
type field struct {
	name string
	on   string
	sub  []field
}

// operation reads the name of a query and what it selects. It knows as much
// of GraphQL as the queries of package github are written in.
func operation(query string) (name string, sub []field, err error) {
	p := &parser{tokens: tokenize(query)}
	switch p.next() {
	case "query", "mutation":
	default:
		return "", nil, fmt.Errorf("no operation in %.60q", query)
	}
	name = p.next()
	p.arguments()
	sub, err = p.selection()
	return name, sub, err
}

type parser struct {
	tokens []string
	at     int
}

func (p *parser) peek() string {
	if p.at >= len(p.tokens) {
		return ""
	}
	return p.tokens[p.at]
}

func (p *parser) next() string {
	t := p.peek()
	p.at++
	return t
}

// arguments passes over what is in parentheses.
func (p *parser) arguments() {
	if p.peek() != "(" {
		return
	}
	for depth := 0; ; {
		switch p.next() {
		case "(":
			depth++
		case ")":
			depth--
		case "":
			return
		}
		if depth == 0 {
			return
		}
	}
}

func (p *parser) selection() ([]field, error) {
	if t := p.next(); t != "{" {
		return nil, fmt.Errorf("expected {, not %q", t)
	}
	var out []field
	for {
		switch t := p.next(); t {
		case "}":
			return out, nil
		case "":
			return nil, fmt.Errorf("the query ends early")
		case "...":
			if on := p.next(); on != "on" {
				return nil, fmt.Errorf("expected on, not %q", on)
			}
			f := field{on: p.next()}
			sub, err := p.selection()
			if err != nil {
				return nil, err
			}
			f.sub = sub
			out = append(out, f)
		default:
			f := field{name: t}
			p.arguments()
			if p.peek() == "{" {
				sub, err := p.selection()
				if err != nil {
					return nil, err
				}
				f.sub = sub
			}
			out = append(out, f)
		}
	}
}

func tokenize(s string) []string {
	var out []string
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case strings.ContainsRune(" \t\r\n,", rune(c)):
			i++
		case strings.HasPrefix(s[i:], "..."):
			out = append(out, "...")
			i += 3
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			j := i
			for j < len(s) && (s[j] == '_' || s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z' || s[j] >= '0' && s[j] <= '9') {
				j++
			}
			out = append(out, s[i:j])
			i = j
		default:
			out = append(out, string(c))
			i++
		}
	}
	return out
}

// prune keeps of a value what a query selects, so that a client only gets
// what it asked for.
func prune(v any, sub []field) (any, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case []any:
		out := make([]any, len(v))
		for i := range v {
			var err error
			if out[i], err = prune(v[i], sub); err != nil {
				return nil, err
			}
		}
		return out, nil
	case object:
		if len(sub) == 0 {
			return nil, fmt.Errorf("a selection of fields is missing")
		}
		out := map[string]any{}
		for _, f := range sub {
			if f.on != "" {
				if v["__typename"] != f.on {
					continue
				}
				part, err := prune(v, f.sub)
				if err != nil {
					return nil, err
				}
				for k, x := range part.(map[string]any) {
					out[k] = x
				}
				continue
			}
			x, ok := v[f.name]
			if !ok {
				return nil, fmt.Errorf("field '%s' doesn't exist on type '%v'", f.name, v["__typename"])
			}
			var err error
			if out[f.name], err = prune(x, f.sub); err != nil {
				return nil, fmt.Errorf("%s: %w", f.name, err)
			}
		}
		return out, nil
	}
	if len(sub) > 0 {
		return nil, fmt.Errorf("selections can't be made on scalars")
	}
	return v, nil
}
