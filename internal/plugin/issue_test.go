package plugin

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/tracker/linear/lineartest"
)

func TestCoreStop(t *testing.T) {
	k := newTick(t)
	k.linear.Edit(func(d *lineartest.Data) { d.Add("ENG-1", "in_progress", "flow:run", "type:bug") })
	mark := core.Stopped{V: 1, Issue: "ENG-1", Stage: "dev", Reason: "a step failed", Run: "20261130T100000Z-aaaa", At: time.Now().UTC()}
	for range 2 {
		// The second goes on with one that was cut off.
		if log, code := k.task("stop", map[string]any{"issue": "ENG-1", "stopped": mark}, nil); code != 0 {
			t.Fatalf("exit %d: %s", code, log)
		}
		k.linear.Edit(func(d *lineartest.Data) {
			if got := d.LabelNames(d.Issue("ENG-1")); !slices.Equal(got, []string{"flow:stopped", "type:bug"}) {
				t.Errorf("labels %v", got)
			}
			cs := d.CommentsOf("ENG-1")
			if len(cs) != 1 || cs[0].ID != mark.Comment() || !strings.Contains(cs[0].Body, "in the stage dev: a step failed") ||
				!strings.Contains(cs[0].Body, "`flow:run`") || !strings.Contains(cs[0].Body, "20261130T100000Z-aaaa") {
				t.Errorf("comments %+v", cs)
			}
		})
	}
	if log, code := k.task("stop", map[string]any{"issue": "ENG-2", "stopped": mark}, nil); code != 1 || !strings.Contains(log, "not the mark of the issue") {
		t.Errorf("exit %d: %s", code, log)
	}
	if log, code := k.task("stop", map[string]any{"issue": "../x", "stopped": mark}, nil); code != 1 || !strings.Contains(log, "not the key of an issue") {
		t.Errorf("exit %d: %s", code, log)
	}
}

func TestCoreMove(t *testing.T) {
	k := newTick(t)
	k.linear.Edit(func(d *lineartest.Data) {
		d.Add("ENG-1", "ready_to_dev", "flow:run")
		d.Add("ENG-2", "todo", "flow:run")
	})
	var out struct {
		Moved bool `json:"moved"`
	}
	post := core.Note("ENG-1", "otherwise", "dev", "specs/ENG-1/ lacks plan")
	in := map[string]any{"issue": "ENG-1", "from": "ready_to_dev", "to": "inbox", "type": "bug", "posts": []core.Post{post}}
	if log, code := k.task("move", in, &out); code != 0 || !out.Moved {
		t.Errorf("exit %d: %+v: %s", code, out, log)
	}
	k.linear.Edit(func(d *lineartest.Data) {
		if got := d.StateName(d.Issue("ENG-1")); got != "inbox" {
			t.Errorf("in %s", got)
		}
		if cs := d.CommentsOf("ENG-1"); len(cs) != 1 || cs[0].ID != post.ID || cs[0].Body != "**OpsTruss Flow**, dev: specs/ENG-1/ lacks plan\n" {
			t.Errorf("comments %+v", cs)
		}
		if got := d.LabelNames(d.Issue("ENG-1")); !slices.Equal(got, []string{"flow:run", "type:bug"}) {
			t.Errorf("labels %v", got)
		}
	})
	// A person moved it, and without a comment.
	in = map[string]any{"issue": "ENG-2", "from": "ready_to_dev", "to": "inbox", "posts": []core.Post{}}
	if log, code := k.task("move", in, &out); code != 0 || out.Moved || !strings.Contains(log, "stays where a person moved it") {
		t.Errorf("exit %d: %+v: %s", code, out, log)
	}
	k.linear.Edit(func(d *lineartest.Data) {
		if got := d.StateName(d.Issue("ENG-2")); got != "todo" || len(d.CommentsOf("ENG-2")) != 0 {
			t.Errorf("in %s, %+v", got, d.CommentsOf("ENG-2"))
		}
	})
}

func TestCoreTell(t *testing.T) {
	k := newTick(t)
	k.linear.Edit(func(d *lineartest.Data) { d.Add("ENG-1", "inbox", "flow:run") })
	dir := filepath.Join(k.root, "templates")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "status.md"), []byte("Status: {{state}}\nPenahan: {{blockers}}\nRun: {{run}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, facts := range []map[string]any{{"state": "blocked", "blockers": []string{"ENG-2", "OPS-3"}}, {"state": "running", "run": "r1"}} {
		if log, code := k.task("tell", map[string]any{"issue": "ENG-1", "facts": facts}, nil); code != 0 {
			t.Fatalf("exit %d: %s", code, log)
		}
	}
	k.linear.Edit(func(d *lineartest.Data) {
		if cs := d.CommentsOf("ENG-1"); len(cs) != 1 || cs[0].Body != "Status: running\nRun: r1\n" || cs[0].Edits != 1 || !core.OwnComment("ENG-1", cs[0].ID) {
			t.Errorf("comments %+v", cs)
		}
	})
	if log, code := k.task("tell", map[string]any{"issue": "ENG-1", "facts": map[string]any{"mood": "good"}}, nil); code != 1 || !strings.Contains(log, "no variable mood") {
		t.Errorf("exit %d: %s", code, log)
	}
	if log, code := k.task("tell", map[string]any{"issue": "ENG-1", "facts": map[string]any{"state": 1}}, nil); code != 1 || !strings.Contains(log, "neither text nor a list") {
		t.Errorf("exit %d: %s", code, log)
	}
}
