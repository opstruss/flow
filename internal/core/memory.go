package core

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/config"
)

// The keys of kv, each with the name of an issue or an agent after it.
const (
	ClaimKey   = "claim-"
	RecordKey  = "issue-"
	StoppedKey = "stopped-"
	PausedKey  = "paused-"
)

// MemoryVersion is the version of what this build writes to kv, and the
// latest that it reads.
const MemoryVersion = 1

// Claim is kv claim-<issue>: the stage that runs for an issue. The key of
// kv is in lowercase, so the claim holds the key of the issue as well.
type Claim struct {
	V        int             `json:"v"`
	Issue    string          `json:"issue"`
	Stage    string          `json:"stage"`
	Workflow string          `json:"workflow"`
	Attempt  int             `json:"attempt"`
	Settings config.Resolved `json:"settings"`
	// Identities are those that the stage acts as.
	Identities Identities `json:"identities,omitzero"`
	// Run is the id of the run of the stage: "" until the daemon gives it.
	Run string `json:"run"`
	// State is the state that the issue is in while the stage runs, and
	// Target the one that the stage moves it to, written before the move,
	// so that its own move is not taken for that of a person.
	State  string `json:"state"`
	Target string `json:"target"`
	// Started is when dispatch asked for the run.
	Started time.Time `json:"started"`
	// Resumes counts how often the run of the attempt ended before the
	// stage did, and the attempt went on in another.
	Resumes int `json:"resumes,omitzero"`
	// Step is the step that runs, and Worker its worker: each worker that
	// the flow started and has not let go is here, or in the mark of the
	// stop of its issue.
	Step   string `json:"step"`
	Worker string `json:"worker"`
	// Cut is why the run ended before the stage did, when the stage goes on
	// by itself, and Free that this does not count as a resume.
	Cut  string `json:"cut"`
	Free bool   `json:"free"`
}

// Identities are the identities of the file that a stage acts as, or "" for
// what it does not do.
type Identities struct {
	// Author writes code, pushes, opens pull requests, and answers reviews.
	Author string `json:"author,omitempty"`
	// Reviewer reviews pull requests, and Merger merges them.
	Reviewer string `json:"reviewer,omitempty"`
	Merger   string `json:"merger,omitempty"`
}

// Record is kv issue-<issue>: what an issue keeps from stage to stage,
// until it is done.
type Record struct {
	V     int    `json:"v"`
	Issue string `json:"issue"`
	// Stage is the last stage that began.
	Stage string `json:"stage"`
	// Attempts, Rounds, and Resumes count, for each stage, its attempts,
	// its rejections, and the resumes of its last attempt.
	Attempts map[string]int `json:"attempts,omitempty"`
	Rounds   map[string]int `json:"rounds,omitempty"`
	Resumes  map[string]int `json:"resumes,omitempty"`
	// Blockers are the issues that block it, as the issue says.
	Blockers []string `json:"blockers,omitempty"`
	// Scope are the repositories that its plan changes, or none for all.
	Scope []string `json:"scope,omitempty"`
	// Author and Reviewer are the identities that the issue keeps, from the
	// first stage that acted as them.
	Author   string `json:"author,omitempty"`
	Reviewer string `json:"reviewer,omitempty"`
	// Slug names the branches of the issue, and Repos hold what is published
	// of each repository.
	Slug  string               `json:"slug,omitempty"`
	Repos map[string]Published `json:"repos,omitempty"`
	// Fixes counts, for each stage, how often its last attempt went back to
	// its agent for what may not be published.
	Fixes map[string]int `json:"fixes,omitempty"`
	// Judged is the stage and attempt whose result the counts hold, so that
	// a finish that was cut off does not count it twice.
	Judged string `json:"judged,omitempty"`
	// Since is when the issue stopped before a person last set run again:
	// the comments after it answer the stop. Granted is when that was, from
	// when the token limits count anew.
	Since   time.Time `json:"since,omitzero"`
	Granted time.Time `json:"granted,omitzero"`
}

// Published is what is published of a repository for an issue.
type Published struct {
	Branch string `json:"branch"`
	// Head is the commit that the flow pushed last, and Pushed when.
	Head   string    `json:"head,omitempty"`
	Pushed time.Time `json:"pushed,omitzero"`
	// Pull is the number of the pull request, and URL its address.
	Pull   int    `json:"pull,omitzero"`
	URL    string `json:"url,omitempty"`
	Public bool   `json:"public,omitzero"`
	// Reviewed is the commit that the reviewer reviewed last.
	Reviewed string `json:"reviewed,omitempty"`
	Merged   bool   `json:"merged,omitzero"`
}

// Pulls are the addresses of the pull requests of the issue.
func (r Record) Pulls() []string {
	urls := []string{}
	for _, name := range slices.Sorted(maps.Keys(r.Repos)) {
		if url := r.Repos[name].URL; url != "" {
			urls = append(urls, url)
		}
	}
	return urls
}

// With is the record with what is published of a repository.
func (r Record) With(repo string, p Published) Record {
	repos := maps.Clone(r.Repos)
	if repos == nil {
		repos = map[string]Published{}
	}
	repos[repo] = p
	r.Repos = repos
	return r
}

// judged names an attempt of a stage whose result was judged.
func judged(stage string, attempt int) string { return fmt.Sprintf("judged %s %d", stage, attempt) }

// began reports whether the last attempt of a stage began, and its result
// was not judged yet, so that it can go on.
func (r Record) began(stage string) bool {
	n := r.Attempts[stage]
	return n > 0 && r.Judged != judged(stage, n)
}

// Stopped is kv stopped-<issue>: why an issue stopped, until a person sets
// run again.
type Stopped struct {
	V      int    `json:"v"`
	Issue  string `json:"issue"`
	Stage  string `json:"stage"`
	Reason string `json:"reason"`
	// Run is the run whose log says more, and Tokens what each stage used.
	Run    string `json:"run"`
	Tokens string `json:"tokens,omitempty"`
	// Worker is the worker that is kept open for the answer of a person.
	Worker string    `json:"worker,omitempty"`
	At     time.Time `json:"at"`
	// Told is true once the issue says so: its comment is there, and its
	// label is stopped. Until then the stop goes on, whatever was cut off.
	Told bool `json:"told"`
}

// Comment is the id of the comment that says why the issue stopped.
func (s Stopped) Comment() string {
	return CommentID(s.Issue, "stop "+s.At.UTC().Format(time.RFC3339Nano))
}

// Memory is what kv holds of the issues, by the key of the issue.
type Memory struct {
	Claims  map[string]Claim
	Records map[string]Record
	Stopped map[string]Stopped
	// Paused says, for an agent that is left alone for now, why.
	Paused map[string]string
	// Unreadable says, for an issue, what kv holds of it that this build
	// does not read, as what a later version wrote.
	Unreadable map[string]string
}

// KVName is how the key of an issue is written in the keys of kv, which
// take lowercase letters only.
func KVName(issue string) string { return strings.ToLower(issue) }

var issueKey = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[0-9]+$`)

// IsIssueKey reports whether s is a key of an issue, as ENG-12.
func IsIssueKey(s string) bool { return issueKey.MatchString(s) }

// CompareKeys orders the keys of issues by team, then from the oldest, so
// that ENG-2 comes before ENG-10.
func CompareKeys(a, b string) int {
	teamA, numA, _ := strings.Cut(a, "-")
	teamB, numB, _ := strings.Cut(b, "-")
	return cmp.Or(cmp.Compare(teamA, teamB), cmp.Compare(len(numA), len(numB)), cmp.Compare(numA, numB))
}

// ReadMemory reads what kv holds under the keys of claims, records,
// stopped issues, and paused agents.
func ReadMemory(kv map[string]jsontext.Value) Memory {
	m := Memory{Claims: map[string]Claim{}, Records: map[string]Record{}, Stopped: map[string]Stopped{},
		Paused: map[string]string{}, Unreadable: map[string]string{}}
	for key, raw := range kv {
		if agent, ok := strings.CutPrefix(key, PausedKey); ok {
			var p struct {
				Reason string `json:"reason"`
			}
			_ = json.Unmarshal(raw, &p)
			m.Paused[agent] = cmp.Or(p.Reason, "its provider asked to wait")
			continue
		}
		prefix, name, _ := strings.Cut(key, "-")
		// The keys of issues are uppercase, so the name gives them back.
		issue := strings.ToUpper(name)
		if !IsIssueKey(issue) {
			continue
		}
		var err error
		switch prefix + "-" {
		case ClaimKey:
			err = readMemory(raw, issue, m.Claims)
		case RecordKey:
			err = readMemory(raw, issue, m.Records)
		case StoppedKey:
			err = readMemory(raw, issue, m.Stopped)
		}
		if err != nil {
			m.Unreadable[issue] = fmt.Sprintf("kv %s: %v", key, err)
		}
	}
	return m
}

// readMemory reads one value of an issue into m, when this build reads its
// version.
func readMemory[T any](raw jsontext.Value, issue string, m map[string]T) error {
	var head struct {
		V     int    `json:"v"`
		Issue string `json:"issue"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return err
	}
	switch {
	case head.V > MemoryVersion:
		return fmt.Errorf("version %d, which a later opstruss-flow wrote", head.V)
	case head.V < 1:
		return fmt.Errorf("no version")
	case head.Issue != issue:
		return fmt.Errorf("the issue %q", head.Issue)
	}
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	m[issue] = v
	return nil
}
