package plugin

import (
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/opstruss/flow/internal/core"
	"github.com/opstruss/flow/internal/template"
	"github.com/opstruss/flow/internal/tracker"
)

// The tasks of the plugin core that write to the issue. Each can run
// again: a comment has an id of its own, and a move looks where the issue
// is.
func init() {
	maps.Copy(tasks["core"], map[string]task{
		"stop": coreStop,
		"move": coreMove,
		"tell": coreTell,
	})
}

// issueTask is what each task that writes to an issue gets.
type issueTask struct {
	issue, root, label string
	tracker            tracker.Tracker
}

func (c *Call) issueTask() (issueTask, error) {
	var t issueTask
	cfg, err := c.Config()
	if err != nil {
		return t, err
	}
	var a tracker.Applied
	for name, v := range map[string]any{"issue": &t.issue, "root": &t.root, "tracker": &a} {
		if err := c.input(name, v); err != nil {
			return t, err
		}
	}
	if !core.IsIssueKey(t.issue) {
		return t, fmt.Errorf("%q is not the key of an issue", t.issue)
	}
	t.label = cfg.Flow.Label + ":" + core.FlowRun
	t.tracker, err = c.tracker(cfg, a)
	return t, err
}

// coreStop tells an issue that it stopped: a comment that says why, and
// the label stopped in place of run.
func coreStop(c *Call) error {
	t, err := c.issueTask()
	if err != nil {
		return err
	}
	var mark core.Stopped
	if err := c.input("stopped", &mark); err != nil {
		return err
	}
	if mark.Issue != t.issue || mark.At.IsZero() {
		return errors.New("the input stopped is not the mark of the issue")
	}
	body, err := template.Message(t.root, "stop", map[string]string{"stage": mark.Stage, "reason": mark.Reason, "label": t.label, "tokens": mark.Tokens, "run": mark.Run})
	if err != nil {
		return err
	}
	ctx, stop := cancellable()
	defer stop()
	// The comment comes first: it is what tells a person.
	if err := t.tracker.Comment(ctx, t.issue, mark.Comment(), body); err != nil {
		return err
	}
	return t.tracker.Stop(ctx, t.issue)
}

// coreMove moves an issue, with the comments and the type that it gets
// there, unless a person moved it meanwhile.
func coreMove(c *Call) error {
	t, err := c.issueTask()
	if err != nil {
		return err
	}
	var in struct {
		from, to, typ string
		posts         []core.Post
	}
	for name, v := range map[string]any{"from": &in.from, "to": &in.to, "type": &in.typ, "posts": &in.posts} {
		if err := c.input(name, v); err != nil {
			return err
		}
	}
	bodies := make([]string, len(in.posts))
	for i, p := range in.posts {
		if bodies[i], err = template.Message(t.root, p.Message, p.Vars); err != nil {
			return err
		}
	}
	ctx, stop := cancellable()
	defer stop()
	for i, p := range in.posts {
		if err := t.tracker.Comment(ctx, t.issue, p.ID, bodies[i]); err != nil {
			return err
		}
	}
	if in.typ != "" {
		if err := t.tracker.SetType(ctx, t.issue, in.typ); err != nil {
			return err
		}
	}
	moved, err := t.tracker.Move(ctx, t.issue, in.from, in.to)
	if err != nil {
		return err
	}
	if !moved {
		c.logf("%s is not in %s any more; it stays where a person moved it", t.issue, in.from)
	}
	return c.WriteOutputs(map[string]bool{"moved": moved})
}

// coreTell writes the one comment of an issue that says where it is.
func coreTell(c *Call) error {
	t, err := c.issueTask()
	if err != nil {
		return err
	}
	var facts map[string]any
	if err := c.input("facts", &facts); err != nil {
		return err
	}
	vars := map[string]string{}
	for name, v := range facts {
		switch v := v.(type) {
		case nil:
		case []any:
			var items []string
			for _, item := range v {
				items = append(items, fmt.Sprint(item))
			}
			vars[name] = strings.Join(items, ", ")
		case string:
			vars[name] = v
		default:
			return fmt.Errorf("the fact %s is neither text nor a list", name)
		}
	}
	body, err := template.Message(t.root, "status", vars)
	if err != nil {
		return err
	}
	ctx, stop := cancellable()
	defer stop()
	return t.tracker.Comment(ctx, t.issue, core.CommentID(t.issue, "status"), body)
}
