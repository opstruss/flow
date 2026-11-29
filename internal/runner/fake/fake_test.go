package fake

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/opstruss/flow/internal/runner"
)

func TestRunner(t *testing.T) {
	dir := t.TempDir()
	r := &Runner{Agent: func(s runner.Step) runner.Result {
		if err := os.WriteFile(filepath.Join(s.Folder, "result.json"), []byte(`{"verdict":"pass"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		return runner.Result{Status: runner.Done, Summary: "wrote it"}
	}}
	ctx := context.Background()
	res, err := r.Run(ctx, runner.Step{Folder: dir, Request: "r1"})
	if err != nil || res.Status != runner.Done || res.Worker != "fake-worker-1" || res.Usage == nil {
		t.Fatalf("got %+v %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "result.json")); err != nil {
		t.Error(err)
	}
	_ = r.Stop(ctx, "w1")
	_ = r.Release(ctx, res.Worker)
	_ = r.Forget(ctx, dir)
	if len(r.Steps()) != 1 || !slices.Equal(r.Stopped(), []string{"w1"}) || !slices.Equal(r.Released(), []string{"fake-worker-1"}) ||
		!slices.Equal(r.Forgotten(), []string{dir}) {
		t.Errorf("calls %v %v %v %v", r.Steps(), r.Stopped(), r.Released(), r.Forgotten())
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := r.Run(cctx, runner.Step{}); err == nil {
		t.Error("a cancelled step ran")
	}
}
