package core

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"slices"
)

// Writes is what the component does after a tick of dispatch, by the name
// of the issue in kv. Each write names what kv held when dispatch read it,
// and happens only while kv still holds that, so a stage that goes on
// meanwhile wins over dispatch.
type Writes struct {
	// Cancel are the runs to cancel: their issues moved.
	Cancel map[string]CancelRun `json:"cancel"`
	// End are the claims to drop.
	End map[string]EndClaim `json:"end"`
	// Reinstall are the issues that a person set run on again.
	Reinstall map[string]ReinstallIssue `json:"reinstall"`
	// Start are the stages to start.
	Start map[string]StartStage `json:"start"`
	// Stop are the issues that stop.
	Stop map[string]StopIssue `json:"stop"`
	// Move are the issues that go to the state otherwise.
	Move map[string]MoveIssue `json:"move"`
	// Block are the issues whose blockers changed.
	Block map[string]BlockIssue `json:"block"`
	// Cleanup are the issues with a folder to remove, and Forget those of
	// which only kv keeps something.
	Cleanup map[string]ForgetIssue `json:"cleanup"`
	Forget  map[string]ForgetIssue `json:"forget"`
}

// CancelRun is a run to cancel while its claim stays as it is.
type CancelRun struct {
	Claim jsontext.Value `json:"claim"`
	Run   string         `json:"run"`
}

// EndClaim is a claim to drop, with the worker to let go.
type EndClaim struct {
	Claim  jsontext.Value `json:"claim"`
	Worker string         `json:"worker"`
}

// ReinstallIssue is a record to write in place of Before, the mark of the
// stop to remove, and the worker to let go.
type ReinstallIssue struct {
	Record  Record         `json:"record"`
	Before  jsontext.Value `json:"before"`
	Stopped jsontext.Value `json:"stopped"`
	Worker  string         `json:"worker"`
}

// StartStage is the claim of a stage to write in place of Before, and the run
// to ask the daemon for; when the daemon gives none, Before comes back.
type StartStage struct {
	Claim  Claim          `json:"claim"`
	Before jsontext.Value `json:"before"`
}

// StopIssue is the mark of a stop to write in place of Before, which the
// issue is told of, and the claim to drop, or null.
type StopIssue struct {
	Issue   string         `json:"issue"`
	Stopped jsontext.Value `json:"stopped"`
	Before  jsontext.Value `json:"before"`
	Claim   jsontext.Value `json:"claim"`
	Worker  string         `json:"worker"`
}

// MoveIssue is an issue to move, with comments that say why.
type MoveIssue struct {
	Issue string `json:"issue"`
	From  string `json:"from"`
	To    string `json:"to"`
	Posts []Post `json:"posts"`
}

// BlockIssue is an issue whose status names its blockers, and the record
// to write in place of Before.
type BlockIssue struct {
	Issue    string         `json:"issue"`
	Stage    string         `json:"stage"`
	Blockers []string       `json:"blockers"`
	Record   Record         `json:"record"`
	Before   jsontext.Value `json:"before"`
}

// ForgetIssue is what kv holds of an issue to remove, or null.
type ForgetIssue struct {
	Issue   string         `json:"issue"`
	Record  jsontext.Value `json:"record"`
	Stopped jsontext.Value `json:"stopped"`
}

// WritesOf gives what the component writes for the actions of a tick, from
// what dispatch read, with kv as the component gave it.
func WritesOf(in Input, kv map[string]jsontext.Value, acts []Action) Writes {
	w := Writes{Cancel: map[string]CancelRun{}, End: map[string]EndClaim{}, Reinstall: map[string]ReinstallIssue{},
		Start: map[string]StartStage{}, Stop: map[string]StopIssue{}, Move: map[string]MoveIssue{},
		Block: map[string]BlockIssue{}, Cleanup: map[string]ForgetIssue{}, Forget: map[string]ForgetIssue{}}
	held := func(prefix, name string) jsontext.Value {
		if v := kv[prefix+name]; len(v) > 0 {
			return v
		}
		return jsontext.Value("null")
	}
	for _, a := range acts {
		name := KVName(a.Issue)
		switch a.Kind {
		case Cancel:
			w.Cancel[name] = CancelRun{Claim: held(ClaimKey, name), Run: a.Run}
		case Drop, Release:
			w.End[name] = EndClaim{Claim: held(ClaimKey, name), Worker: a.Worker}
		case Reinstall:
			w.Reinstall[name] = ReinstallIssue{Record: in.reinstalled(a.Issue), Before: held(RecordKey, name), Stopped: held(StoppedKey, name), Worker: a.Worker}
		case Stop:
			st := StopIssue{Issue: a.Issue, Before: held(StoppedKey, name), Claim: held(ClaimKey, name), Worker: a.Worker}
			if mark, ok := in.Stopped[a.Issue]; ok && !mark.Told {
				st.Stopped = st.Before
			} else {
				if _, again := w.Reinstall[name]; again {
					st.Before = jsontext.Value("null")
				}
				st.Stopped = value(Stopped{V: MemoryVersion, Issue: a.Issue, Stage: a.Stage, Reason: a.Reason, Run: in.Run, At: in.Now})
			}
			w.Stop[name] = st
		case Otherwise:
			// A stage that a new attempt sends back says so again.
			w.Move[name] = MoveIssue{Issue: a.Issue, From: a.State, To: a.To, Posts: []Post{
				Note(a.Issue, "otherwise "+a.Stage+" "+string(value(in.Records[a.Issue].Attempts)), a.Stage, a.Reason)}}
		case Blocked:
			r := in.Records[a.Issue]
			_, again := w.Reinstall[name]
			if again || slices.Equal(r.Blockers, a.Blockers) {
				// One record is written once a tick.
				continue
			}
			r.V, r.Issue, r.Blockers = MemoryVersion, a.Issue, a.Blockers
			w.Block[name] = BlockIssue{Issue: a.Issue, Stage: a.Stage, Blockers: a.Blockers, Record: r, Before: held(RecordKey, name)}
		case Cleanup:
			left := ForgetIssue{Issue: a.Issue, Record: held(RecordKey, name), Stopped: held(StoppedKey, name)}
			if in.Folders[a.Issue] {
				w.Cleanup[name] = left
			} else {
				w.Forget[name] = left
			}
		case NewClaim, Continue, Resume:
			w.Start[name] = StartStage{Before: held(ClaimKey, name), Claim: Claim{V: MemoryVersion, Issue: a.Issue, Stage: a.Stage,
				Workflow: a.Workflow, Attempt: a.Attempt, Settings: a.Settings, Identities: a.Identities, State: a.State, Started: in.Now, Resumes: a.Resumes, Worker: a.Worker}}
		}
	}
	return w
}

// value is v as kv holds it.
func value(v any) jsontext.Value {
	b, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		// Only types of this package come here, which marshal.
		panic(err)
	}
	return b
}

// reinstalled is the record of an issue that a person set run on again:
// its rejections and resumes count anew, and so do the tokens that it may
// use.
func (in Input) reinstalled(issue string) Record {
	r := in.Records[issue]
	r.V, r.Issue = MemoryVersion, issue
	r.Attempts = maps.Clone(r.Attempts)
	r.Rounds, r.Resumes, r.Fixes = nil, nil, nil
	r.Since, r.Granted = in.Stopped[issue].At, in.Now
	return r
}
