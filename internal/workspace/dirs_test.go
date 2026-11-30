package workspace

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/opstruss/flow/internal/config"
)

var ctx = context.Background()

// TestMain makes the test binary a program that holds the lock of an issue
// when HOLD_WORK is set, with a child, until it is killed.
func TestMain(m *testing.M) {
	if work := os.Getenv("HOLD_WORK"); work != "" {
		if _, err := (Dirs{Work: work}).Lock(ctx, "ENG-1", os.Getenv("HOLD_RUN"), &bytes.Buffer{}); err != nil {
			panic(err)
		}
		cmd := exec.Command("sleep", "60")
		if err := cmd.Start(); err != nil {
			panic(err)
		}
		if err := os.WriteFile(filepath.Join(work, "held"), nil, 0o600); err != nil {
			panic(err)
		}
		_ = cmd.Wait()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// hold starts a program of the run that holds the lock of ENG-1 in a
// process group of its own, as OpsTruss starts one.
func hold(t *testing.T, work, run string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "HOLD_WORK="+work, "HOLD_RUN="+run)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	})
	for range 200 {
		if _, err := os.Stat(filepath.Join(work, "held")); err == nil {
			return cmd
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the program does not hold the lock")
	return nil
}

// TestLock kills what another run left in the folder of the issue, with
// what it started, and waits for a program of the same run.
func TestLock(t *testing.T) {
	d := Dirs{Work: t.TempDir()}
	left := hold(t, d.Work, "r1")
	var log bytes.Buffer
	unlock, err := d.Lock(ctx, "ENG-1", "r2", &log)
	if err != nil || !strings.Contains(log.String(), "killing the program that the run r1 left in the folder of ENG-1") {
		t.Fatalf("%v: %s", err, log.String())
	}
	_ = left.Wait()
	for range 100 {
		// The child is of the group as well.
		if err := syscall.Kill(-left.Process.Pid, 0); err != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := syscall.Kill(-left.Process.Pid, 0); err == nil {
		t.Error("the group of the program lives")
	}
	unlock()

	if err := os.Remove(filepath.Join(d.Work, "held")); err != nil {
		t.Fatal(err)
	}
	same := hold(t, d.Work, "r2")
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if _, err := d.Lock(short, "ENG-1", "r2", &log); err == nil || !strings.Contains(err.Error(), "waiting for the folder of ENG-1") {
		t.Errorf("got %v", err)
	}
	if err := same.Process.Signal(syscall.Signal(0)); err != nil {
		t.Errorf("a program of the same run was killed: %v", err)
	}
}

func TestSlot(t *testing.T) {
	d := Dirs{Work: t.TempDir()}
	slot := func(issue string, want int) {
		t.Helper()
		if got, err := d.Slot(issue); err != nil || got != want {
			t.Errorf("%s has %d, %v; want %d", issue, got, err, want)
		}
	}
	slot("ENG-1", 1)
	slot("ENG-2", 2)
	slot("ENG-3", 3)
	slot("ENG-1", 1)
	if err := os.RemoveAll(d.IssueDir("ENG-2")); err != nil {
		t.Fatal(err)
	}
	slot("ENG-4", 2)
	slot("ENG-5", 4)
}

func TestClonePath(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	d := Dirs{Root: "/ws", Work: "/work"}
	for path, want := range map[string]string{"": "/work/repos/app", "../app": "/app", "repos/app": "/ws/repos/app", "/src/app/": "/src/app", "~/app": "/home/me/app"} {
		cfg := &config.Config{Repos: map[string]*config.Repo{"app": {Path: path}}}
		if got := d.CloneDir(cfg, "app"); got != want {
			t.Errorf("%q: %s, want %s", path, got, want)
		}
	}
}

// put writes a file of a test.
func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func root(t *testing.T, dir string) *os.Root {
	t.Helper()
	r, err := openRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestCopyTree(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	put(t, filepath.Join(src, "a.md"), "a")
	put(t, filepath.Join(src, "sub/run.sh"), "#!/bin/sh\n")
	put(t, filepath.Join(src, "skip/b.md"), "b")
	if err := os.Chmod(filepath.Join(src, "sub/run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(t.TempDir(), "secret")
	put(t, secret, "secret")
	// Links in the source are not followed, and one at the target is not
	// written through.
	for link, to := range map[string]string{filepath.Join(src, "link.md"): secret, filepath.Join(src, "dir"): filepath.Dir(secret), filepath.Join(dst, "to", "a.md"): secret} {
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
	}
	got, err := copyTree(root(t, src), ".", root(t, dst), "to", func(rel string) bool { return rel == "skip" })
	if err != nil || strings.Join(got, " ") != "a.md sub/run.sh" {
		t.Errorf("copied %v, %v", got, err)
	}
	if b, _ := os.ReadFile(secret); string(b) != "secret" {
		t.Error("a link at the target was written through")
	}
	if info, err := os.Lstat(filepath.Join(dst, "to", "sub", "run.sh")); err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Errorf("%v, %v", info, err)
	}
	if got, err := copyTree(root(t, src), "none", root(t, dst), "to", nil); err != nil || got != nil {
		t.Errorf("a folder that is not there: %v, %v", got, err)
	}
	if err := os.Truncate(filepath.Join(src, "a.md"), fileMost+1); err != nil {
		t.Fatal(err)
	}
	if _, err := copyTree(root(t, src), ".", root(t, dst), "to", nil); err == nil || !strings.Contains(err.Error(), "larger than 4 MiB") {
		t.Errorf("got %v", err)
	}
	// A folder that a link leads out is not written into.
	out := t.TempDir()
	if err := os.Symlink(out, filepath.Join(dst, "specs")); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(root(t, dst), "specs/ENG-1/issue.md", []byte("x"), 0o644); err == nil {
		t.Error("a link led out of the folder")
	}
	if entries, _ := os.ReadDir(out); len(entries) != 0 {
		t.Errorf("wrote %v", entries)
	}
}

func TestTreeDigest(t *testing.T) {
	dir := t.TempDir()
	digest := func() string {
		t.Helper()
		d, err := treeDigest(dir, func(rel string) bool { return rel == "settings.local.json" })
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	empty := digest()
	write := func(name, text string) {
		t.Helper()
		put(t, filepath.Join(dir, name), text)
	}
	write("settings.json", "{}")
	one := digest()
	write("settings.local.json", `{"env":{}}`)
	if one == empty || digest() != one {
		t.Error("the digest does not follow the files that count")
	}
	write("settings.json", "{ }")
	if digest() == one {
		t.Error("a changed file")
	}
	write("settings.json", "{}")
	if digest() != one {
		t.Error("the same file again")
	}
	if err := os.Symlink("/etc", filepath.Join(dir, "skills")); err != nil {
		t.Fatal(err)
	}
	if digest() == one {
		t.Error("a link")
	}
}

func TestArchive(t *testing.T) {
	d := Dirs{Root: t.TempDir(), Work: t.TempDir()}
	if err := d.Archive("ENG-1"); err != nil {
		t.Fatal(err)
	}
	for n, want := range []string{"ENG-1", "ENG-1-2", "ENG-1-3"} {
		put(t, filepath.Join(d.SpecsDir("ENG-1"), "spec.md"), strings.Repeat("x", n+1))
		if err := d.Archive("ENG-1"); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(d.Root, "specs", "archive", want, "spec.md"))
		if err != nil || len(b) != n+1 {
			t.Errorf("%s: %s, %v", want, b, err)
		}
	}
	if _, err := os.Stat(d.SpecsDir("ENG-1")); !os.IsNotExist(err) {
		t.Errorf("the record is there: %v", err)
	}
}
