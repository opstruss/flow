// Package yaml reads the YAML that opstruss-flow.yaml is written in, with
// the standard library only.
//
// It reads block and flow collections; plain, quoted, literal, and folded
// scalars; and comments. It refuses what it does not read rather than guess:
// anchors, aliases, tags, complex keys, merge keys, and a second document.
// A plain scalar resolves as OpsTruss resolves it when it reads the file with
// fromYAML: null, true and false, integers, floats, and text otherwise, so
// `yes` and `20M` are text.
package yaml

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Kind is the kind of a node.
type Kind uint8

// The kinds of nodes.
const (
	Scalar Kind = iota + 1
	Mapping
	Sequence
)

// Style is how a scalar is written.
type Style uint8

// The styles of scalars.
const (
	Plain Style = iota
	SingleQuoted
	DoubleQuoted
	Literal
	Folded
)

// Node is a value of the document, with the line where it starts.
type Node struct {
	Kind  Kind
	Style Style
	Line  int
	// Text is the value of a scalar, without its quotes or escapes.
	Text string
	// Content holds the items of a sequence, or the keys and values of a
	// mapping in turn: key, value, key, value.
	Content []*Node
}

// Error is a document that cannot be read, at a line of it.
type Error struct {
	Line int
	Msg  string
}

func (e *Error) Error() string {
	return fmt.Sprintf("line %d: %s", e.Line, e.Msg)
}

// Parse reads one document. An empty document is a nil node.
func Parse(src []byte) (*Node, error) {
	p := &parser{src: normalize(src), line: 1}
	if err := p.advance(); err != nil {
		return nil, err
	}
	if p.indent == 0 && p.marker("---") {
		p.pos += 3
		if err := p.endLine(); err != nil {
			return nil, err
		}
		if err := p.advance(); err != nil {
			return nil, err
		}
	}
	if p.indent < 0 {
		return nil, nil
	}
	n, err := p.block(p.indent, -1)
	if err != nil {
		return nil, err
	}
	if p.indent >= 0 {
		if p.indent == 0 && (p.marker("---") || p.marker("...")) {
			return nil, p.errorf("a second document is not read; write one document")
		}
		return nil, p.errorf("unexpected content; check its indentation")
	}
	return n, nil
}

// normalize drops a byte order mark and carriage returns before line feeds.
func normalize(src []byte) []byte {
	s := strings.TrimPrefix(string(src), "\ufeff")
	return []byte(strings.ReplaceAll(s, "\r\n", "\n"))
}

type parser struct {
	src []byte
	pos int
	// line is the line of pos, from 1, and start is the offset where that
	// line starts.
	line  int
	start int
	// indent is the indentation of the line of content that the cursor is
	// at, after advance, or -1 at the end of the document.
	indent int
}

func (p *parser) errorf(format string, args ...any) error {
	return &Error{Line: p.line, Msg: fmt.Sprintf(format, args...)}
}

func (p *parser) eof() bool { return p.pos >= len(p.src) }

func (p *parser) peek() byte {
	if p.eof() {
		return 0
	}
	return p.src[p.pos]
}

func (p *parser) peekAt(i int) byte {
	if p.pos+i >= len(p.src) {
		return 0
	}
	return p.src[p.pos+i]
}

func (p *parser) col() int { return p.pos - p.start }

// newline consumes the line feed at the cursor.
func (p *parser) newline() {
	p.pos++
	p.line++
	p.start = p.pos
}

// blank reports whether c ends a token: a space, a tab, a line feed, or the
// end of the document.
func blank(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == 0 }

// marker reports whether the cursor is at a document marker such as ---.
func (p *parser) marker(m string) bool {
	return p.col() == 0 && strings.HasPrefix(string(p.src[p.pos:]), m) && blank(p.peekAt(len(m)))
}

func (p *parser) skipInline() {
	for p.peek() == ' ' || p.peek() == '\t' {
		p.pos++
	}
}

// atLineEnd reports whether only spaces and a comment are left on the line.
func (p *parser) atLineEnd() bool {
	i := p.pos
	for i < len(p.src) && (p.src[i] == ' ' || p.src[i] == '\t') {
		i++
	}
	if i >= len(p.src) || p.src[i] == '\n' {
		return true
	}
	return p.src[i] == '#' && (i == p.start || blank(p.src[i-1]))
}

// endLine consumes spaces and a comment up to the end of the line, and
// fails on anything else.
func (p *parser) endLine() error {
	if !p.atLineEnd() {
		p.skipInline()
		return p.errorf("unexpected %q after the value", p.rest())
	}
	for !p.eof() && p.peek() != '\n' {
		p.pos++
	}
	return nil
}

// rest is what is left of the line at the cursor, for messages.
func (p *parser) rest() string {
	i := p.pos
	for i < len(p.src) && p.src[i] != '\n' {
		i++
	}
	s := string(p.src[p.pos:i])
	if len(s) > 40 {
		s = s[:40] + "…"
	}
	return s
}

// advance moves the cursor past the line feed at the end of its line, then
// past blank lines and comments, to the first character of the next line of
// content, and sets indent.
func (p *parser) advance() error {
	if p.col() != 0 {
		for !p.eof() && p.peek() != '\n' {
			p.pos++
		}
		if !p.eof() {
			p.newline()
		}
	}
	for !p.eof() {
		ind := 0
		for p.peekAt(ind) == ' ' {
			ind++
		}
		c := p.peekAt(ind)
		switch c {
		case '\n':
			p.pos += ind
			p.newline()
			continue
		case 0:
			p.pos += ind
			p.indent = -1
			return nil
		case '\t':
			if ind == 0 {
				return &Error{Line: p.line, Msg: "a tab at the start of a line; indent with spaces"}
			}
			rest := ind
			for p.peekAt(rest) == ' ' || p.peekAt(rest) == '\t' {
				rest++
			}
			if b := p.peekAt(rest); b == '\n' || b == 0 || b == '#' {
				p.pos += rest
				for !p.eof() && p.peek() != '\n' {
					p.pos++
				}
				continue
			}
			return &Error{Line: p.line, Msg: "a tab in the indentation; indent with spaces"}
		case '#':
			for !p.eof() && p.peek() != '\n' {
				p.pos++
			}
			continue
		}
		p.pos += ind
		p.indent = ind
		return nil
	}
	p.indent = -1
	return nil
}

// isItem reports whether the cursor is at the dash of a sequence item.
func (p *parser) isItem() bool {
	return p.peek() == '-' && blank(p.peekAt(1))
}

// isKey reports whether the line at the cursor starts with a key and a
// colon, as a mapping entry does.
func (p *parser) isKey() bool {
	c := p.peek()
	switch c {
	case '"', '\'':
		save := *p
		defer func() { *p = save }()
		if _, err := p.quoted(false); err != nil {
			return false
		}
		p.skipInline()
		return p.peek() == ':' && blank(p.peekAt(1))
	case '[', '{', '#', '|', '>', '&', '*', '!', '%', '@', '`', ',', ']', '}':
		return false
	case '?', ':':
		if blank(p.peekAt(1)) {
			return false
		}
	}
	for i := p.pos; i < len(p.src) && p.src[i] != '\n'; i++ {
		if p.src[i] == '#' && i > p.pos && blank(p.src[i-1]) {
			return false
		}
		if p.src[i] == ':' && (i+1 >= len(p.src) || blank(p.src[i+1])) {
			return true
		}
	}
	return false
}

// unsupported refuses what this reader does not read, at the cursor.
func (p *parser) unsupported() error {
	switch c := p.peek(); c {
	case '&':
		return p.errorf("an anchor (&) is not read; write the value out")
	case '*':
		return p.errorf("an alias (*) is not read; write the value out")
	case '!':
		return p.errorf("a tag (!) is not read; write the value without it")
	case '?':
		if blank(p.peekAt(1)) {
			return p.errorf("a complex key (?) is not read; write a plain key")
		}
	case '%', '@', '`':
		return p.errorf("%q cannot start a plain value; quote it", string(c))
	}
	return nil
}

// block reads the node at the cursor, which is at column ind. Lines that
// continue it are indented more than parent.
func (p *parser) block(ind, parent int) (*Node, error) {
	if err := p.unsupported(); err != nil {
		return nil, err
	}
	switch {
	case p.isItem():
		return p.sequence(ind)
	case p.isKey():
		return p.mapping(ind)
	}
	return p.inline(parent)
}

// mapping reads a block mapping whose keys are at column ind; the cursor is
// at its first key.
func (p *parser) mapping(ind int) (*Node, error) {
	m := &Node{Kind: Mapping, Line: p.line}
	seen := map[string]int{}
	for {
		if p.col() != ind {
			return nil, p.errorf("a key at column %d, where the keys before it are at column %d", p.col()+1, ind+1)
		}
		if err := p.unsupported(); err != nil {
			return nil, err
		}
		if !p.isKey() {
			if p.isItem() {
				return nil, p.errorf("a sequence item where a key of the mapping was expected")
			}
			return nil, p.errorf("expected a key and a colon, as key: value")
		}
		key, err := p.key()
		if err != nil {
			return nil, err
		}
		if key.Text == "<<" && key.Style == Plain {
			return nil, &Error{Line: key.Line, Msg: "a merge key (<<) is not read; write the keys out"}
		}
		if line, ok := seen[key.Text]; ok {
			return nil, &Error{Line: key.Line, Msg: fmt.Sprintf("the key %q is already at line %d", key.Text, line)}
		}
		seen[key.Text] = key.Line
		val, err := p.value(ind, key.Line)
		if err != nil {
			return nil, err
		}
		m.Content = append(m.Content, key, val)
		switch {
		case p.indent == 0 && (p.marker("---") || p.marker("...")):
		case p.indent == ind && !p.isItem():
			continue
		case p.indent > ind:
			return nil, p.errorf("unexpected indentation")
		}
		return m, nil
	}
}

// value reads the value of a mapping entry whose key is at column ind and
// line line; the cursor is past the colon.
func (p *parser) value(ind, line int) (*Node, error) {
	p.skipInline()
	if !p.atLineEnd() {
		return p.inline(ind)
	}
	if err := p.advance(); err != nil {
		return nil, err
	}
	switch {
	case p.indent > ind:
		return p.block(p.indent, ind)
	case p.indent == ind && p.isItem():
		return p.sequence(ind)
	}
	return &Node{Kind: Scalar, Line: line}, nil
}

// key reads a key and the colon after it.
func (p *parser) key() (*Node, error) {
	line := p.line
	var n *Node
	if c := p.peek(); c == '"' || c == '\'' {
		var err error
		if n, err = p.quoted(false); err != nil {
			return nil, err
		}
		p.skipInline()
	} else {
		i := p.pos
		for p.src[i] != ':' || i+1 < len(p.src) && !blank(p.src[i+1]) {
			i++
		}
		text := strings.TrimRight(string(p.src[p.pos:i]), " \t")
		n = &Node{Kind: Scalar, Style: Plain, Line: line, Text: text}
		p.pos = i
	}
	p.pos++ // the colon
	return n, nil
}

// sequence reads a block sequence whose dashes are at column ind; the cursor
// is at its first dash.
func (p *parser) sequence(ind int) (*Node, error) {
	s := &Node{Kind: Sequence, Line: p.line}
	for {
		line := p.line
		p.pos++ // the dash
		var item *Node
		var err error
		if p.atLineEnd() {
			if err = p.advance(); err != nil {
				return nil, err
			}
			if p.indent > ind {
				item, err = p.block(p.indent, ind)
			} else {
				item = &Node{Kind: Scalar, Line: line}
			}
		} else {
			p.skipInline()
			item, err = p.block(p.col(), ind)
		}
		if err != nil {
			return nil, err
		}
		s.Content = append(s.Content, item)
		switch {
		case p.indent == ind && p.isItem():
			continue
		case p.indent > ind:
			return nil, p.errorf("unexpected indentation")
		}
		return s, nil
	}
}

// inline reads a value that starts on the line of the cursor: a flow
// collection, a quoted, block, or plain scalar. Lines that continue it are
// indented more than parent. It leaves the cursor at the next line of
// content.
func (p *parser) inline(parent int) (*Node, error) {
	if err := p.unsupported(); err != nil {
		return nil, err
	}
	var n *Node
	var err error
	switch p.peek() {
	case '[', '{':
		n, err = p.flow()
	case '"', '\'':
		n, err = p.quoted(true)
	case '|', '>':
		return p.blockScalar(parent)
	default:
		return p.plain(parent)
	}
	if err != nil {
		return nil, err
	}
	if err := p.endLine(); err != nil {
		return nil, err
	}
	return n, p.advance()
}

// plain reads a plain scalar of the block context, whose lines after the
// first are indented more than parent.
func (p *parser) plain(parent int) (*Node, error) {
	n := &Node{Kind: Scalar, Style: Plain, Line: p.line}
	if c := p.peek(); c == '-' && blank(p.peekAt(1)) || c == ',' || c == ']' || c == '}' {
		return nil, p.errorf("%q cannot start a plain value; quote it", string(c))
	}
	first, comment, err := p.plainLine()
	if err != nil {
		return nil, err
	}
	text := first
	for !comment {
		// Look at the next lines without consuming a line that ends the
		// scalar.
		save := *p
		for !p.eof() && p.peek() != '\n' {
			p.pos++
		}
		breaks := 0
		cont := false
		for !p.eof() {
			p.newline()
			ind := 0
			for p.peekAt(ind) == ' ' {
				ind++
			}
			end := ind
			for p.peekAt(end) == ' ' || p.peekAt(end) == '\t' {
				end++
			}
			c := p.peekAt(end)
			if c == '\n' {
				breaks++
				p.pos += end
				continue
			}
			marker := ind == 0 && (p.marker("---") || p.marker("..."))
			if c != 0 && c != '#' && ind > parent && p.peekAt(ind) != '\t' && !marker {
				p.pos += ind
				cont = true
			}
			break
		}
		if !cont {
			*p = save
			break
		}
		var more string
		if more, comment, err = p.plainLine(); err != nil {
			return nil, err
		}
		if breaks == 0 {
			text += " " + more
		} else {
			text += strings.Repeat("\n", breaks) + more
		}
	}
	n.Text = text
	return n, p.advance()
}

// plainLine reads the part of a plain scalar on the line of the cursor, up
// to a comment or the end of the line, and reports whether a comment ends
// it.
func (p *parser) plainLine() (string, bool, error) {
	i := p.pos
	comment := false
	for i < len(p.src) && p.src[i] != '\n' {
		if p.src[i] == '#' && i > p.pos && blank(p.src[i-1]) {
			comment = true
			break
		}
		if p.src[i] == ':' && (i+1 >= len(p.src) || blank(p.src[i+1])) {
			line := p.line
			return "", false, &Error{Line: line, Msg: "a colon and a space inside a value; quote the value, or put the key on its own line"}
		}
		i++
	}
	text := strings.TrimRight(string(p.src[p.pos:i]), " \t")
	p.pos = i
	return text, comment, nil
}

// quoted reads a single- or double-quoted scalar, which may go on over
// several lines when multiline is true.
func (p *parser) quoted(multiline bool) (*Node, error) {
	q := p.peek()
	n := &Node{Kind: Scalar, Line: p.line, Style: SingleQuoted}
	if q == '"' {
		n.Style = DoubleQuoted
	}
	p.pos++
	var b []byte
	hard := 0 // the length of b that folding keeps: escapes count as text
	for {
		if p.eof() {
			return nil, &Error{Line: n.Line, Msg: "a quoted value without its closing quote"}
		}
		c := p.peek()
		switch {
		case c == q && q == '\'' && p.peekAt(1) == '\'':
			b = append(b, '\'')
			p.pos += 2
			hard = len(b)
			continue
		case c == q:
			p.pos++
			n.Text = string(b)
			return n, nil
		case c == '\n':
			if !multiline {
				return nil, p.errorf("a quoted key over several lines")
			}
			for len(b) > hard && (b[len(b)-1] == ' ' || b[len(b)-1] == '\t') {
				b = b[:len(b)-1]
			}
			breaks := 0
			for p.peek() == '\n' {
				p.newline()
				for p.peek() == ' ' || p.peek() == '\t' {
					p.pos++
				}
				if p.peek() == '\n' {
					breaks++
				}
			}
			if breaks == 0 {
				b = append(b, ' ')
			} else {
				b = append(b, strings.Repeat("\n", breaks)...)
			}
			continue
		case c == '\\' && q == '"':
			if p.peekAt(1) == '\n' {
				p.pos++
				p.newline()
				for p.peek() == ' ' || p.peek() == '\t' {
					p.pos++
				}
				continue
			}
			r, size, err := p.escape()
			if err != nil {
				return nil, err
			}
			b = utf8.AppendRune(b, r)
			p.pos += size
			hard = len(b)
			continue
		}
		b = append(b, c)
		p.pos++
		if c != ' ' && c != '\t' {
			hard = len(b)
		}
	}
}

var escapes = map[byte]rune{
	'0': 0, 'a': '\a', 'b': '\b', 't': '\t', '\t': '\t', 'n': '\n', 'v': '\v',
	'f': '\f', 'r': '\r', 'e': 0x1b, ' ': ' ', '"': '"', '/': '/', '\\': '\\',
	'N': 0x85, '_': 0xa0, 'L': 0x2028, 'P': 0x2029,
}

// escape reads the escape at the cursor, a backslash and what follows it,
// and returns the rune and the length of the escape.
func (p *parser) escape() (rune, int, error) {
	c := p.peekAt(1)
	if r, ok := escapes[c]; ok {
		return r, 2, nil
	}
	digits := map[byte]int{'x': 2, 'u': 4, 'U': 8}[c]
	if digits == 0 {
		return 0, 0, p.errorf("the escape \\%s is not one of YAML", string(c))
	}
	end := p.pos + 2 + digits
	if end > len(p.src) {
		return 0, 0, p.errorf("the escape \\%s needs %d hex digits", string(c), digits)
	}
	v, err := strconv.ParseUint(string(p.src[p.pos+2:end]), 16, 32)
	if err != nil || !utf8.ValidRune(rune(v)) {
		return 0, 0, p.errorf("the escape \\%s needs %d hex digits of a character", string(c), digits)
	}
	return rune(v), 2 + digits, nil
}

// blockScalar reads a literal (|) or folded (>) scalar, whose lines are
// indented more than parent.
func (p *parser) blockScalar(parent int) (*Node, error) {
	n := &Node{Kind: Scalar, Line: p.line, Style: Literal}
	if p.peek() == '>' {
		n.Style = Folded
	}
	p.pos++
	chomp := byte(0)
	explicit := 0
	for range 2 {
		switch c := p.peek(); {
		case (c == '-' || c == '+') && chomp == 0:
			chomp = c
			p.pos++
		case c >= '1' && c <= '9' && explicit == 0:
			explicit = int(c - '0')
			p.pos++
		}
	}
	if err := p.endLine(); err != nil {
		return nil, err
	}
	// indent is the indentation of the text, found at its first line unless
	// the header gives it.
	indent := -1
	if explicit > 0 {
		indent = max(parent, 0) + explicit
	}
	var lines []string
	for !p.eof() && p.peek() == '\n' {
		save := *p
		p.newline()
		ind := 0
		for p.peekAt(ind) == ' ' {
			ind++
		}
		c := p.peekAt(ind)
		if c == 0 && ind == 0 {
			break
		}
		if c == '\n' || c == 0 {
			p.pos += ind
			lines = append(lines, "")
			continue
		}
		if indent < 0 {
			if ind <= parent {
				*p = save
				break
			}
			indent = ind
		}
		if ind < indent {
			*p = save
			break
		}
		p.pos += indent
		i := p.pos
		for i < len(p.src) && p.src[i] != '\n' {
			i++
		}
		lines = append(lines, string(p.src[p.pos:i]))
		p.pos = i
	}
	// Trailing empty lines belong to the chomping, not to the text.
	trailing := 0
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		trailing++
		lines = lines[:len(lines)-1]
	}
	var text string
	if n.Style == Literal {
		text = strings.Join(lines, "\n")
	} else {
		text = fold(lines)
	}
	switch {
	case len(lines) == 0:
		if chomp == '+' {
			text = strings.Repeat("\n", trailing)
		}
	case chomp == '-':
	case chomp == '+':
		text += "\n" + strings.Repeat("\n", trailing)
	default:
		text += "\n"
	}
	n.Text = text
	// The cursor is at the end of the last line of the scalar.
	return n, p.advance()
}

// fold joins the lines of a folded scalar: a line break between two lines
// of text is a space, an empty line is a line break, and lines indented
// more than the others keep their line breaks.
func fold(lines []string) string {
	var b strings.Builder
	first := true
	prevMore := false
	empty := 0
	for _, l := range lines {
		if l == "" {
			empty++
			continue
		}
		more := l[0] == ' ' || l[0] == '\t'
		switch {
		case first:
			b.WriteString(strings.Repeat("\n", empty))
		case more || prevMore:
			b.WriteString(strings.Repeat("\n", empty+1))
		case empty == 0:
			b.WriteByte(' ')
		default:
			b.WriteString(strings.Repeat("\n", empty))
		}
		b.WriteString(l)
		first, prevMore, empty = false, more, 0
	}
	return b.String()
}

// flow reads a flow collection, which may go on over several lines.
func (p *parser) flow() (*Node, error) {
	open := p.peek()
	n := &Node{Kind: Sequence, Line: p.line}
	closer := byte(']')
	if open == '{' {
		n.Kind = Mapping
		closer = '}'
	}
	p.pos++
	seen := map[string]int{}
	for {
		if err := p.flowSpace(); err != nil {
			return nil, err
		}
		if p.peek() == closer {
			p.pos++
			return n, nil
		}
		if p.eof() {
			return nil, &Error{Line: n.Line, Msg: fmt.Sprintf("%q without its closing %q", string(open), string(closer))}
		}
		item, err := p.flowNode()
		if err != nil {
			return nil, err
		}
		if err := p.flowSpace(); err != nil {
			return nil, err
		}
		if n.Kind == Mapping {
			if item.Kind != Scalar {
				return nil, &Error{Line: item.Line, Msg: "a collection as a key is not read; write a plain key"}
			}
			if p.peek() != ':' {
				return nil, p.errorf("expected a colon after the key %q", item.Text)
			}
			p.pos++
			if line, ok := seen[item.Text]; ok {
				return nil, &Error{Line: item.Line, Msg: fmt.Sprintf("the key %q is already at line %d", item.Text, line)}
			}
			seen[item.Text] = item.Line
			if err := p.flowSpace(); err != nil {
				return nil, err
			}
			val := &Node{Kind: Scalar, Line: p.line}
			if c := p.peek(); c != ',' && c != closer {
				if val, err = p.flowNode(); err != nil {
					return nil, err
				}
				if err := p.flowSpace(); err != nil {
					return nil, err
				}
			}
			n.Content = append(n.Content, item, val)
		} else {
			if p.peek() == ':' {
				return nil, p.errorf("a key and value inside [ ] is not read; write it as { }")
			}
			n.Content = append(n.Content, item)
		}
		switch p.peek() {
		case ',':
			p.pos++
		case closer:
		case 0:
			return nil, &Error{Line: n.Line, Msg: fmt.Sprintf("%q without its closing %q", string(open), string(closer))}
		default:
			return nil, p.errorf("expected %q or %q, not %q", ",", string(closer), p.rest())
		}
	}
}

// flowSpace skips spaces, line breaks, and comments inside a flow
// collection.
func (p *parser) flowSpace() error {
	for !p.eof() {
		switch c := p.peek(); {
		case c == ' ' || c == '\t':
			p.pos++
		case c == '\n':
			p.newline()
		case c == '#' && (p.pos == p.start || blank(p.src[p.pos-1])):
			for !p.eof() && p.peek() != '\n' {
				p.pos++
			}
		default:
			if p.col() == 0 && (p.marker("---") || p.marker("...")) {
				return p.errorf("a document marker inside [ ] or { }")
			}
			return nil
		}
	}
	return nil
}

// flowNode reads one item, key, or value of a flow collection.
func (p *parser) flowNode() (*Node, error) {
	if err := p.unsupported(); err != nil {
		return nil, err
	}
	switch c := p.peek(); c {
	case '[', '{':
		return p.flow()
	case '"', '\'':
		return p.quoted(true)
	case 0:
		return nil, p.errorf("the document ends inside [ ] or { }")
	case ',', ']', '}', '#', '|', '>':
		return nil, p.errorf("%q cannot start a value here; quote it", string(c))
	case '-', ':':
		if blank(p.peekAt(1)) {
			return nil, p.errorf("%q cannot start a value here; quote it", string(c))
		}
	}
	n := &Node{Kind: Scalar, Style: Plain, Line: p.line}
	var b strings.Builder
	for {
		i := p.pos
		for i < len(p.src) {
			c := p.src[i]
			if c == '\n' || c == ',' || c == '[' || c == ']' || c == '{' || c == '}' {
				break
			}
			if c == '#' && i > p.pos && blank(p.src[i-1]) {
				break
			}
			if c == ':' && (i+1 >= len(p.src) || blank(p.src[i+1]) || strings.IndexByte(",[]{}", p.src[i+1]) >= 0) {
				break
			}
			if c == '?' {
				// OpsTruss does not read a plain value with ? inside a
				// flow collection.
				p.pos = i
				return nil, p.errorf("a ? in a value inside [ ] or { }; quote the value")
			}
			i++
		}
		part := strings.TrimRight(string(p.src[p.pos:i]), " \t")
		if b.Len() > 0 && part != "" {
			b.WriteByte(' ')
		}
		b.WriteString(part)
		p.pos = i
		if p.peek() != '\n' {
			break
		}
		// A plain value may go on at the next line.
		save := *p
		if err := p.flowSpace(); err != nil {
			return nil, err
		}
		c := p.peek()
		if c == 0 || strings.IndexByte(",[]{}#", c) >= 0 || c == ':' && (blank(p.peekAt(1)) || strings.IndexByte(",[]{}", p.peekAt(1)) >= 0) {
			*p = save
			break
		}
	}
	n.Text = b.String()
	return n, nil
}

var floatPattern = regexp.MustCompile(`^[-+]?(\.[0-9]+|[0-9]+(\.[0-9]*)?)([eE][-+]?[0-9]+)?$`)

// Value is the node as Go data: map[string]any for a mapping, []any for a
// sequence, and for a scalar nil, bool, int64, float64, or string. Only
// plain scalars resolve to other types than string.
func (n *Node) Value() any {
	if n == nil {
		return nil
	}
	switch n.Kind {
	case Mapping:
		m := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			m[n.Content[i].Text] = n.Content[i+1].Value()
		}
		return m
	case Sequence:
		s := make([]any, 0, len(n.Content))
		for _, item := range n.Content {
			s = append(s, item.Value())
		}
		return s
	}
	if n.Style != Plain {
		return n.Text
	}
	return resolve(n.Text)
}

// resolve gives a plain scalar the type that OpsTruss gives it.
func resolve(s string) any {
	switch s {
	case "", "~", "null", "Null", "NULL":
		return nil
	case "true", "True", "TRUE":
		return true
	case "false", "False", "FALSE":
		return false
	case ".nan", ".NaN", ".NAN":
		return math.NaN()
	case ".inf", ".Inf", ".INF", "+.inf", "+.Inf", "+.INF":
		return math.Inf(1)
	case "-.inf", "-.Inf", "-.INF":
		return math.Inf(-1)
	}
	if c := s[0]; c != '+' && c != '-' && c != '.' && (c < '0' || c > '9') {
		return s
	}
	plain := strings.ReplaceAll(s, "_", "")
	if v, err := strconv.ParseInt(plain, 0, 64); err == nil {
		return v
	}
	if floatPattern.MatchString(plain) {
		if v, err := strconv.ParseFloat(plain, 64); err == nil {
			return v
		}
	}
	return s
}

// LineAt gives the line of the value at a JSON pointer, such as
// /stages/1/role, or of the nearest value above it that the document has.
// For an entry of a mapping it is the line of the key.
func (n *Node) LineAt(pointer string) int {
	if n == nil {
		return 0
	}
	cur := n
	if pointer == "" {
		return cur.Line
	}
	// line is where the value of cur is written: the line of its key, or
	// of the item.
	line := cur.Line
	for _, seg := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		seg = strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")
		var next *Node
		switch cur.Kind {
		case Mapping:
			for j := 0; j+1 < len(cur.Content); j += 2 {
				if cur.Content[j].Text == seg {
					next = cur.Content[j+1]
					line = cur.Content[j].Line
					break
				}
			}
		case Sequence:
			if k, err := strconv.Atoi(seg); err == nil && k >= 0 && k < len(cur.Content) {
				next = cur.Content[k]
				line = next.Line
			}
		}
		if next == nil {
			return line
		}
		cur = next
	}
	return line
}
