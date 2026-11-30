package publish

import (
	"regexp"
	"strings"
)

// Glob is a pattern of paths of a repository, as .github/workflows/**: *
// and ? stay within a folder, and ** goes through folders. One that ends in
// / stands for all that is in the folder.
func Glob(pattern string) *regexp.Regexp {
	if strings.HasSuffix(pattern, "/") {
		pattern += "**"
	}
	var b strings.Builder
	b.WriteString("^")
	segments := strings.Split(pattern, "/")
	for i, s := range segments {
		last := i == len(segments)-1
		if s == "**" {
			if last {
				b.WriteString(".*")
			} else {
				b.WriteString("(?:.*/)?")
			}
			continue
		}
		for _, r := range s {
			switch r {
			case '*':
				b.WriteString("[^/]*")
			case '?':
				b.WriteString("[^/]")
			default:
				b.WriteString(regexp.QuoteMeta(string(r)))
			}
		}
		if !last {
			b.WriteString("/")
		}
	}
	b.WriteString("$")
	return regexp.MustCompile(b.String())
}
