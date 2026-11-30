package git

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// File is a file that differs between two trees.
type File struct {
	// Status is A for a file that is new, M for one that changed, D for one
	// that is gone, R for one that moved, and T for one of another type.
	Status string `json:"status"`
	Path   string `json:"path"`
	// From is the path of a file that moved, before.
	From  string `json:"from,omitempty"`
	Hunks []Hunk `json:"hunks,omitempty"`
}

// Hunk is a part of a file that differs, with the lines around it.
type Hunk struct {
	// Old and New are the first lines of the part before and after, and
	// OldLines and NewLines how many it has.
	Old, OldLines int
	New, NewLines int
	// Lines are its lines, each after "+", "-", or " ".
	Lines []string
}

// Line is a line of a file, with its number.
type Line struct {
	N    int
	Text string
}

// Added are the lines of the file that were not there before.
func (f File) Added() []Line {
	var lines []Line
	for _, h := range f.Hunks {
		n := h.New
		for _, l := range h.Lines {
			switch l[0] {
			case '+':
				lines = append(lines, Line{N: n, Text: l[1:]})
				n++
			case ' ':
				n++
			}
		}
	}
	return lines
}

// Removed are the lines of the file that are gone.
func (f File) Removed() []string {
	var lines []string
	for _, h := range f.Hunks {
		for _, l := range h.Lines {
			if l[0] == '-' {
				lines = append(lines, l[1:])
			}
		}
	}
	return lines
}

// Shows reports whether the diff of the file shows a line, of the file as
// it is, or with left, as it was.
func (f File) Shows(line int, left bool) bool {
	for _, h := range f.Hunks {
		first, n := h.New, h.NewLines
		if left {
			first, n = h.Old, h.OldLines
		}
		if line >= first && line < first+n {
			return true
		}
	}
	return false
}

// Diff gives the files that differ between two trees, with context lines
// around each part that does. A file that is not text has no parts.
func (g Git) Diff(ctx context.Context, from, to string, context int) ([]File, error) {
	names, err := g.Run(ctx, "diff", "--no-ext-diff", "--no-textconv", "-M", "--name-status", "-z", from, to, "--")
	if err != nil {
		return nil, err
	}
	files, err := statuses(names)
	if err != nil || len(files) == 0 {
		return files, err
	}
	text, err := g.Run(ctx, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "-M", "--src-prefix=a/", "--dst-prefix=b/",
		"-U"+strconv.Itoa(context), "--inter-hunk-context=0", from, to, "--")
	if err != nil {
		return nil, err
	}
	sections, err := hunks(text)
	if err != nil {
		return nil, err
	}
	if len(sections) != len(files) {
		return nil, fmt.Errorf("git diff shows %d files, and names %d", len(sections), len(files))
	}
	for i := range files {
		files[i].Hunks = sections[i]
	}
	return files, nil
}

// statuses reads what git diff --name-status -z prints.
func statuses(text string) ([]File, error) {
	var files []File
	fields := strings.Split(strings.TrimSuffix(text, "\x00"), "\x00")
	for i := 0; i < len(fields) && fields[i] != ""; {
		status := fields[i][:1]
		n := 1
		if status == "R" || status == "C" {
			n = 2
		}
		if i+n >= len(fields) {
			return nil, fmt.Errorf("git diff: no path after %s", fields[i])
		}
		f := File{Status: status, Path: fields[i+n]}
		if n == 2 {
			f.From = fields[i+1]
		}
		files = append(files, f)
		i += n + 1
	}
	return files, nil
}

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// hunks reads a diff: the parts of each of its files, in their order.
func hunks(text string) ([][]Hunk, error) {
	var out [][]Hunk
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); {
		switch {
		case strings.HasPrefix(lines[i], "diff --git "):
			out = append(out, nil)
			i++
		case strings.HasPrefix(lines[i], "@@ ") && len(out) > 0:
			m := hunkHeader.FindStringSubmatch(lines[i])
			if m == nil {
				return nil, fmt.Errorf("git diff: %q", lines[i])
			}
			h := Hunk{Old: number(m[1], 0), OldLines: number(m[2], 1), New: number(m[3], 0), NewLines: number(m[4], 1)}
			i++
			for before, after := h.OldLines, h.NewLines; before > 0 || after > 0; i++ {
				if i >= len(lines) {
					return nil, fmt.Errorf("git diff: a part of a file ends early")
				}
				switch l := lines[i]; {
				case strings.HasPrefix(l, "\\"):
					continue
				case strings.HasPrefix(l, "+"):
					after--
					h.Lines = append(h.Lines, l)
				case strings.HasPrefix(l, "-"):
					before--
					h.Lines = append(h.Lines, l)
				default:
					// Git writes an empty line of the context without its space
					// when a person asks for that.
					before--
					after--
					h.Lines = append(h.Lines, " "+strings.TrimPrefix(l, " "))
				}
			}
			out[len(out)-1] = append(out[len(out)-1], h)
		default:
			i++
		}
	}
	return out, nil
}

// number reads a number of a header, or gives what it stands for without
// one.
func number(s string, without int) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return without
	}
	return n
}
