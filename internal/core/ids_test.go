package core

import (
	"regexp"
	"testing"
)

func TestCommentID(t *testing.T) {
	uuid4 := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	seen := map[string]bool{}
	for _, issue := range []string{"ENG-1", "ENG-12"} {
		for _, purpose := range []string{"status", "stop 2026-11-30T10:00:00Z", "stop 2026-11-30T10:00:01Z", ""} {
			id := CommentID(issue, purpose)
			if !uuid4.MatchString(id) || seen[id] || id != CommentID(issue, purpose) {
				t.Errorf("%s %q: %s", issue, purpose, id)
			}
			seen[id] = true
			if !OwnComment(issue, id) || OwnComment("ENG-2", id) {
				t.Errorf("%s %q: OwnComment of %s", issue, purpose, id)
			}
		}
	}
	for _, id := range []string{"", "x", "6f9619ff-8b86-4011-b42d-00c04fc964ff", "6f9619ff8b864011b42d00c04fc964ff00"} {
		if OwnComment("ENG-1", id) {
			t.Errorf("OwnComment of %q", id)
		}
	}
}
