package publish

import (
	"regexp"
	"strings"
)

var (
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	heading     = regexp.MustCompile(`^#{1,6}\s+\S`)
	checkbox    = regexp.MustCompile(`^[-*+]\s+\[([ xX])\]\s+(.*)$`)
	blankLines  = regexp.MustCompile(`\n{3,}`)
)

// WithoutComments is a text without the comments of HTML, which a template
// has for who fills it.
func WithoutComments(text string) string {
	text = htmlComment.ReplaceAllString(strings.ReplaceAll(text, "\r\n", "\n"), "")
	return strings.TrimSpace(blankLines.ReplaceAllString(text, "\n\n"))
}

// frame are the headings and the checkboxes of a template, outside of its
// code.
func frame(text string) (headings, boxes []string) {
	fenced := false
	for _, l := range strings.Split(WithoutComments(text), "\n") {
		l = strings.TrimSpace(l)
		switch m := checkbox.FindStringSubmatch(l); {
		case strings.HasPrefix(l, "```"):
			fenced = !fenced
		case fenced:
		case heading.MatchString(l):
			headings = append(headings, l)
		case m != nil:
			boxes = append(boxes, strings.TrimSpace(m[2]))
		}
	}
	return headings, boxes
}

// Unfilled says what a text lacks of the template that it fills: a heading,
// in its place, or a checkbox, ticked or not.
func Unfilled(template, text string) []string {
	wantHeadings, wantBoxes := frame(template)
	headings, boxes := frame(text)
	var lacks []string
	for _, h := range wantHeadings {
		found := false
		for i, got := range headings {
			if got == h {
				headings, found = headings[i+1:], true
				break
			}
		}
		if !found {
			lacks = append(lacks, "the heading "+quote(h))
		}
	}
	left := map[string]int{}
	for _, b := range boxes {
		left[b]++
	}
	for _, b := range wantBoxes {
		if left[b] == 0 {
			lacks = append(lacks, "the checkbox "+quote(b))
		}
		left[b]--
	}
	return lacks
}

func quote(s string) string { return `"` + s + `"` }

// Lines are the lines of a template, which no agent wrote.
func Lines(template string) map[string]bool {
	lines := map[string]bool{}
	for _, l := range strings.Split(template, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines[l] = true
		}
	}
	return lines
}
