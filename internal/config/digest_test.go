package config

import (
	"strings"
	"testing"
)

// TestDigest checks that the digest of a unit follows what the unit
// applies, and only that.
func TestDigest(t *testing.T) {
	load := func(old, new string) *Config {
		t.Helper()
		text := string(readFull(t))
		if old != "" && !strings.Contains(text, old) {
			t.Fatalf("the file has no %q", old)
		}
		c, err := LoadYAML([]byte(strings.Replace(text, old, new, 1)))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	base := load("", "")
	all := map[[2]string]string{}
	for _, u := range [][2]string{{UnitTracker, ""}, {UnitSkill, ""}, {UnitRepo, "source"}, {UnitRepo, "catalog"},
		{UnitIdentity, "coder-bot"}, {UnitIdentity, "first"}} {
		d := base.Digest(u[0], u[1])
		if !strings.HasPrefix(d, "sha256:") {
			t.Errorf("%v: %q", u, d)
		}
		all[u] = d
	}
	cases := []struct {
		name, old, new string
		changes        [][2]string
	}{
		{"nothing", "", "", nil},
		{"a name of a state", "name: Plan Review", "name: Review of the plan", [][2]string{{UnitTracker, ""}}},
		{"a type", "  docs:     {prefix: docs}\n", "  docs:     {prefix: docs}\n  spike:    {prefix: spike}\n", [][2]string{{UnitTracker, ""}}},
		{"the prefix of a type", "{prefix: docs}", "{prefix: doc}", nil},
		{"the base of a repository", "    base: main\n    setup:", "    base: trunk\n    setup:", [][2]string{{UnitRepo, "source"}}},
		{"check of a repository", "check: [make, test]", "check: [make, check]", nil},
		{"the same repository over SSH", "https://github.com/acme/app.git", "git@github.com:acme/app.git", nil},
		{"the secret of an identity", "secret: gh_first", "secret: gh_one", [][2]string{{UnitIdentity, "first"}}},
		{"a limit", "review_rounds: 5", "review_rounds: 6", nil},
	}
	for _, c := range cases {
		changed := map[[2]string]bool{}
		for _, u := range c.changes {
			changed[u] = true
		}
		now := load(c.old, c.new)
		for u, d := range all {
			if got := now.Digest(u[0], u[1]); (got != d) != changed[u] {
				t.Errorf("%s: the digest of %v changed: %v, want %v", c.name, u, got != d, changed[u])
			}
		}
	}
	for _, u := range [][2]string{{UnitRepo, "none"}, {UnitIdentity, "none"}, {"runner", ""}} {
		if d := base.Digest(u[0], u[1]); d != "" {
			t.Errorf("%v: %q", u, d)
		}
	}
}
