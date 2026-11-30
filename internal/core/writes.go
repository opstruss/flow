package core

import (
	"encoding/json/jsontext"
	"maps"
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

// ReinstallIssue is a record to write in place of Before, and the mark of the
// stop to remove.
type ReinstallIssue struct {
	Record  Record         `json:"record"`
	Before  jsontext.Value `json:"before"`
	Stopped jsontext.Value `json:"stopped"`
}

// StartStage is the claim of a stage to write in place of Before, and the run
// to ask the daemon for; when the daemon gives none, Before comes back.
type StartStage struct {
	Claim  Claim          `json:"claim"`
	Before jsontext.Value `json:"before"`
}

// WritesOf gives what the component writes for the actions of a tick, from
// what dispatch read, with kv as the component gave it.
func WritesOf(in Input, kv map[string]jsontext.Value, acts []Action) Writes {
	w := Writes{Cancel: map[string]CancelRun{}, End: map[string]EndClaim{}, Reinstall: map[string]ReinstallIssue{}, Start: map[string]StartStage{}}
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
			w.Reinstall[name] = ReinstallIssue{Record: in.reinstalled(a.Issue), Before: held(RecordKey, name), Stopped: held(StoppedKey, name)}
		case NewClaim, Continue, Resume:
			w.Start[name] = StartStage{Before: held(ClaimKey, name), Claim: Claim{V: MemoryVersion, Issue: a.Issue, Stage: a.Stage,
				Workflow: a.Workflow, Attempt: a.Attempt, Settings: a.Settings, State: a.State, Started: in.Now, Resumes: a.Resumes}}
		}
	}
	return w
}

// reinstalled is the record of an issue that a person set run on again:
// its rejections and resumes count anew, and so do the tokens that it may
// use.
func (in Input) reinstalled(issue string) Record {
	r := in.Records[issue]
	r.V, r.Issue = MemoryVersion, issue
	r.Attempts = maps.Clone(r.Attempts)
	r.Rounds, r.Resumes = nil, nil
	r.Since, r.Granted = in.Stopped[issue].At, in.Now
	return r
}
