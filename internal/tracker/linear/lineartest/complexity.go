package lineartest

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
)

// MaxComplexity is the complexity above which Linear refuses a query.
const MaxComplexity = 10_000

var tokenPattern = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|[A-Za-z_][A-Za-z0-9_]*|-?[0-9]+(?:\.[0-9]+)?|[{}()\[\]:$!=,]`)

// Complexity is the complexity of a query as Linear counts it: a field is
// a tenth of a point, an object a point, and a connection multiplies what
// each of its nodes takes by first, or 50 without it.
func Complexity(query string) (int, error) {
	p := &parser{tokens: tokenPattern.FindAllString(query, -1)}
	for p.peek() != "{" {
		// The operation, its name, and its variables.
		if p.next() == "" {
			return 0, fmt.Errorf("no selection in %.60q", query)
		}
	}
	set, err := p.set()
	if err != nil {
		return 0, err
	}
	return int(math.Ceil(set.cost() - 1e-9)), nil
}

type field struct {
	name  string
	first float64
	set   fields
}

type fields []field

func (fs fields) cost() float64 {
	sum := 0.0
	for _, f := range fs {
		switch {
		case f.set == nil:
			sum += 0.1
		case f.set.nodes() != nil:
			for _, sub := range f.set {
				if sub.name == "nodes" {
					sum += f.first * (1 + sub.set.cost())
				} else {
					sum += fields{sub}.cost()
				}
			}
		default:
			sum += 1 + f.set.cost()
		}
	}
	return sum
}

// nodes is the field nodes of a connection, or nil.
func (fs fields) nodes() *field {
	for i := range fs {
		if fs[i].name == "nodes" {
			return &fs[i]
		}
	}
	return nil
}

type parser struct{ tokens []string }

func (p *parser) peek() string {
	if len(p.tokens) == 0 {
		return ""
	}
	return p.tokens[0]
}

func (p *parser) next() string {
	t := p.peek()
	if t != "" {
		p.tokens = p.tokens[1:]
	}
	return t
}

// set reads a selection in braces.
func (p *parser) set() (fields, error) {
	if t := p.next(); t != "{" {
		return nil, fmt.Errorf("%q in place of {", t)
	}
	fs := fields{}
	for p.peek() != "}" {
		f := field{name: p.next(), first: 50}
		if f.name == "" {
			return nil, fmt.Errorf("a { without }")
		}
		if p.peek() == ":" {
			// An alias.
			p.next()
			f.name = p.next()
		}
		if p.peek() == "(" {
			if err := p.arguments(&f); err != nil {
				return nil, err
			}
		}
		if p.peek() == "{" {
			var err error
			if f.set, err = p.set(); err != nil {
				return nil, err
			}
		}
		fs = append(fs, f)
	}
	p.next()
	return fs, nil
}

// arguments reads the arguments of a field, of which first counts.
func (p *parser) arguments(f *field) error {
	depth := 0
	for {
		t := p.next()
		switch t {
		case "":
			return fmt.Errorf("a ( without ) after %s", f.name)
		case "(", "{", "[":
			depth++
		case ")", "}", "]":
			if depth--; depth == 0 {
				return nil
			}
		case "first", "last":
			if depth != 1 || p.peek() != ":" {
				continue
			}
			p.next()
			n, err := strconv.ParseFloat(p.next(), 64)
			if err != nil {
				return fmt.Errorf("%s of %s is not a number: a variable would hide the complexity", t, f.name)
			}
			f.first = n
		}
	}
}
