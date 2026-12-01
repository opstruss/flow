// Package config reads opstruss-flow.yaml and checks it.
//
// The component gets the file from OpsTruss as JSON, and opstruss-flow
// validate reads the same file as YAML; both end in Load, so a file means
// the same to each. Keys that the version of the file does not know are
// refused, so that a typo, or a key of a later version, is not left out
// without a word.
package config

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/opstruss/flow/internal/yaml"
)

// Config is opstruss-flow.yaml.
type Config struct {
	Version    int                  `json:"version"`
	Flow       Flow                 `json:"flow"`
	Language   Language             `json:"language"`
	Tracker    Tracker              `json:"tracker"`
	Runner     Runner               `json:"runner"`
	Repos      map[string]*Repo     `json:"repos"`
	Limits     Limits               `json:"limits"`
	Git        Git                  `json:"git"`
	Publish    Publish              `json:"publish"`
	Protect    []string             `json:"protect"`
	Roles      map[string]*Role     `json:"roles"`
	Stages     []*Stage             `json:"stages"`
	Defaults   Defaults             `json:"defaults"`
	Profiles   map[string]Profile   `json:"profiles"`
	Agents     map[string]*Agent    `json:"agents"`
	Identities map[string]*Identity `json:"identities"`
	Types      map[string]*Type     `json:"types"`
	States     []*State             `json:"states"`
}

// Flow is how issues opt in, and where the work of each issue is kept.
type Flow struct {
	// Label is the name of the single-select label group with the values
	// run and stopped.
	Label string `json:"label"`
	// WorkDir holds the clones, worktrees, and role folders; outside the
	// workspace, and $XDG_STATE_HOME/opstruss-flow/<name>/ without it.
	WorkDir string `json:"work_dir"`
}

// Language is the language of each kind of writing, as a language code, or
// issue to follow the language of the issue.
type Language struct {
	Default   string `json:"default"`
	Tracker   string `json:"tracker"`
	Documents string `json:"documents"`
	Review    string `json:"review"`
	Repo      string `json:"repo"`
}

// Tracker is where the issues are.
type Tracker struct {
	Kind    string `json:"kind"`
	Team    string `json:"team"`
	Project string `json:"project"`
	// Identity is the identity that reads and writes issues; without it,
	// the API key in the secret linear.
	Identity string `json:"identity"`
	// SetupIdentity is the identity that the unit tracker uses at up;
	// Identity without it.
	SetupIdentity string `json:"setup_identity"`
}

// Runner runs a step with an agent.
type Runner struct {
	Kind string `json:"kind"`
}

// Repo is a repository of the product.
type Repo struct {
	URL         string   `json:"url"`
	Base        string   `json:"base"`
	Path        string   `json:"path"`
	Setup       []string `json:"setup"`
	SetupFiles  []string `json:"setup_files"`
	Check       []string `json:"check"`
	Merge       string   `json:"merge"`
	After       []string `json:"after"`
	Git         RepoGit  `json:"git"`
	CheckCommit []string `json:"check_commit"`
	PRTemplate  string   `json:"pr_template"`
}

// RepoGit holds the conventions of one repository, over those of git.
type RepoGit struct {
	Branch         string `json:"branch"`
	SubjectPattern string `json:"subject_pattern"`
}

// Limits bound what an issue and the workspace use.
type Limits struct {
	ActiveIssues int      `json:"active_issues"`
	ReviewRounds int      `json:"review_rounds"`
	Resumes      int      `json:"resumes"`
	StepTimeout  Duration `json:"step_timeout"`
	IssueTokens  Tokens   `json:"issue_tokens"`
	StageTokens  Tokens   `json:"stage_tokens"`
	SpawnDepth   int      `json:"spawn_depth"`
	PublishFixes int      `json:"publish_fixes"`
}

// Git is how branches and commits are named.
type Git struct {
	Branch     string `json:"branch"`
	SubjectMax int    `json:"subject_max"`
}

// Publish adds to the checks of what may be published.
type Publish struct {
	Deny  []*Deny  `json:"deny"`
	Allow []*Allow `json:"allow"`
}

// Deny is a pattern that must not be published.
type Deny struct {
	Pattern string   `json:"pattern"`
	In      []string `json:"in"`
}

// Allow excepts text from the soft patterns.
type Allow struct {
	Text    string   `json:"text"`
	Path    string   `json:"path"`
	Builtin string   `json:"builtin"`
	In      []string `json:"in"`
}

// Role is what an agent of a stage gets and may do.
type Role struct {
	Code string             `json:"code"`
	Gets []string           `json:"gets"`
	Can  map[string]*Action `json:"can"`
}

// Action is an action that a role may ask for.
type Action struct {
	Max  int  `json:"max"`
	Flow bool `json:"flow"`
}

// Stage is one step of the flow: the state it takes issues from, the role
// that works on them, and where each verdict moves them.
type Stage struct {
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Queue     string   `json:"queue"`
	Working   string   `json:"working"`
	Role      string   `json:"role"`
	Settings  string   `json:"settings"`
	Pass      string   `json:"pass"`
	Fail      string   `json:"fail"`
	Conflict  string   `json:"conflict"`
	Requires  []string `json:"requires"`
	Otherwise string   `json:"otherwise"`
	Gate      *Gate    `json:"gate"`
}

// SettingsName is the name of the settings that the stage reads.
func (s *Stage) SettingsName() string {
	if s.Settings != "" {
		return s.Settings
	}
	return s.Name
}

// Gate runs before a stage starts.
type Gate struct {
	Role     string `json:"role"`
	Workflow string `json:"workflow"`
}

// Settings are the agent and identities of a stage.
type Settings struct {
	Agent    string `json:"agent"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`
	Author   string `json:"author"`
	Reviewer string `json:"reviewer"`
	Merger   string `json:"merger"`
}

// Defaults are the settings of each stage, by the name of its settings, and
// the type of an issue without one.
type Defaults struct {
	Type     string               `json:"type"`
	Settings map[string]*Settings `json:",embed"`
}

// Profile is a named set of settings, by the name of the settings of a
// stage, which an issue picks with a label.
type Profile map[string]*Settings

// Agent is an agent that stages can use.
type Agent struct {
	Kind    string           `json:"kind"`
	Models  []string         `json:"models"`
	Efforts []string         `json:"efforts"`
	Model   string           `json:"model"`
	Effort  string           `json:"effort"`
	Env     map[string]Value `json:"env"`
}

// Identity is an account of the tracker or the forge.
type Identity struct {
	Kind           string   `json:"kind"`
	Secret         string   `json:"secret"`
	AppID          int64    `json:"app_id"`
	InstallationID int64    `json:"installation_id"`
	ClientID       string   `json:"client_id"`
	Git            *GitUser `json:"git"`
}

// Forge reports whether the identity is an account of the forge, and not of
// the tracker.
func (i *Identity) Forge() bool { return i.Kind == "github" || i.Kind == "github-app" }

// GitUser is the author of commits.
type GitUser struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Type is a type of issue.
type Type struct {
	Prefix    string            `json:"prefix"`
	Base      string            `json:"base"`
	Requires  *[]string         `json:"requires"`
	Workflows map[string]string `json:"workflows"`
}

// State is a state of the workflow of the tracker.
type State struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Color string `json:"color"`
}

// defaults is a Config with the value of each key that a file may leave
// out.
func defaults() *Config {
	return &Config{
		Flow:     Flow{Label: "flow"},
		Language: Language{Default: "en"},
		Limits: Limits{
			ActiveIssues: 3,
			ReviewRounds: 5,
			Resumes:      3,
			StepTimeout:  Duration(2 * time.Hour),
			IssueTokens:  20_000_000,
			SpawnDepth:   1,
			PublishFixes: 2,
		},
		Git: Git{Branch: "{{prefix}}/{{slug}}", SubjectMax: 60},
	}
}

// Load reads opstruss-flow.yaml as JSON, as OpsTruss gives it to the
// component, and checks it. A key with null is as if it were left out. The
// error is an Errors.
func Load(data []byte) (*Config, error) {
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, Errors{{Msg: "not JSON: " + err.Error()}}
	}
	return load(raw)
}

func load(raw any) (*Config, error) {
	if raw == nil {
		return nil, Errors{{Msg: "the file is empty"}}
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, Errors{{Msg: "the file is not a mapping of keys"}}
	}
	if err := checkVersion(m); err != nil {
		return nil, err
	}
	data, err := json.Marshal(dropNulls(raw), json.Deterministic(true))
	if err != nil {
		return nil, Errors{{Msg: err.Error()}}
	}
	c := defaults()
	if err := json.Unmarshal(data, c, json.RejectUnknownMembers(true)); err != nil {
		return nil, Errors{decodeError(err)}
	}
	if errs := c.Validate(); len(errs) > 0 {
		return c, errs
	}
	return c, nil
}

// checkVersion refuses a file of a version that this build does not read
// before its keys are read, since a later version may have other keys.
func checkVersion(m map[string]any) error {
	v, ok := m["version"]
	if !ok || v == nil {
		return Errors{{Path: "/version", Msg: fmt.Sprintf("missing; write version: %d", Version)}}
	}
	n, ok := v.(float64)
	if !ok {
		if i, isInt := v.(int64); isInt {
			n, ok = float64(i), true
		}
	}
	switch {
	case !ok || n != float64(int(n)):
		return Errors{{Path: "/version", Msg: fmt.Sprintf("must be a whole number, as %d", Version)}}
	case int(n) > Version:
		return Errors{{Path: "/version", Msg: fmt.Sprintf("%d is a version of a later opstruss-flow; this one reads version %d", int(n), Version)}}
	case int(n) < 1:
		return Errors{{Path: "/version", Msg: fmt.Sprintf("must be %d", Version)}}
	}
	return nil
}

// Version is the version of opstruss-flow.yaml that Load reads.
const Version = 1

// dropNulls removes the members of objects whose value is null.
func dropNulls(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			if item != nil {
				out[k] = dropNulls(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = dropNulls(item)
		}
		return out
	}
	return v
}

// decodeError turns an error of json into an Error at the path it names.
func decodeError(err error) *Error {
	var se *json.SemanticError
	if !errors.As(err, &se) {
		return &Error{Msg: err.Error()}
	}
	ptr := string(se.JSONPointer)
	if errors.Is(se.Err, json.ErrUnknownName) {
		i := strings.LastIndex(ptr, "/")
		return &Error{Path: ptr, Msg: fmt.Sprintf("unknown key %q", unescape(ptr[i+1:]))}
	}
	if se.Err != nil {
		var ve *valueError
		if errors.As(se.Err, &ve) {
			return &Error{Path: ptr, Msg: ve.msg}
		}
	}
	want := se.GoType.Kind().String()
	switch {
	case se.GoType.Kind().String() == "slice":
		want = "a list"
	case strings.HasPrefix(want, "int"):
		want = "a whole number"
	case want == "map" || want == "struct" || want == "ptr":
		want = "a mapping of keys"
	case want == "string":
		want = "text"
	case want == "bool":
		want = "true or false"
	}
	got := "this value"
	switch se.JSONKind {
	case '"':
		got = "text"
	case '0':
		got = "a number"
	case 't', 'f':
		got = "true or false"
	case '{':
		got = "a mapping"
	case '[':
		got = "a list"
	}
	return &Error{Path: ptr, Msg: fmt.Sprintf("must be %s, not %s", want, got)}
}

// LoadYAML reads opstruss-flow.yaml as written, and checks it. Each Error
// of the result carries the line of its key.
func LoadYAML(data []byte) (*Config, error) {
	n, err := yaml.Parse(data)
	if err != nil {
		var ye *yaml.Error
		if errors.As(err, &ye) {
			return nil, Errors{{Line: ye.Line, Msg: ye.Msg}}
		}
		return nil, Errors{{Msg: err.Error()}}
	}
	c, err := load(n.Value())
	var errs Errors
	if errors.As(err, &errs) {
		for _, e := range errs {
			if e.Path != "" {
				e.Line = n.LineAt(e.Path)
			}
		}
	}
	return c, err
}
