package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/opstruss/flow/internal/runner/orca/orcatest"
)

// orca answers a command of orca, whose state is in dir. Its workers run
// the program agent of dir, each in a process of its own, as Orca runs an
// agent.
func orca(dir string, args []string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	fake := orcatest.Orca{Dir: dir, Agent: func(w orcatest.Worker) (int, error) {
		self, err := os.Executable()
		if err != nil {
			return 0, err
		}
		cmd := exec.Command(self, "orca-agent", dir, w.Dispatch)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			return 0, err
		}
		return cmd.Process.Pid, nil
	}}
	if code := fake.Run(args, os.Stdout); code != 0 {
		os.Exit(code)
	}
	return nil
}

// orcaAgent runs the program that plays the agent of a worker, with the
// title and the prompt of its step, in the folder of the role. Its worker
// reports what it prints: that it finished, or, for the exit code 3, that it
// could not; with any other, it is gone without a word.
func orcaAgent(dir, dispatch string) error {
	var w *orcatest.Worker
	for w == nil {
		w = orcatest.Read(dir).Workers[dispatch]
		time.Sleep(10 * time.Millisecond)
	}
	cmd := exec.Command(filepath.Join(dir, "agent"), w.Title, w.Start["spec-file"])
	cmd.Dir = w.Folder
	cmd.Env = append(os.Environ(), "ORCA_DIR="+dir, "ORCA_WORKER="+dispatch, "ORCA_FOLLOW_UP="+w.Start["body"])
	out, err := cmd.Output()
	e := orcatest.Event{Done: "succeeded", Body: string(out)}
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee) && ee.ExitCode() == 3:
		e.Done = "failed"
	case err != nil:
		e = orcatest.Event{Exit: true}
	}
	orcatest.Edit(dir, func(s *orcatest.State) {
		if w := s.Workers[dispatch]; !slices.Contains(orcatest.Settled, w.State) {
			s.Do(dir, w, e)
		}
	})
	return nil
}

// orcaWorker does something of a worker: what its agent does, or a person.
func orcaWorker(dir, dispatch, what string, args []string) error {
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	var waits string
	orcatest.Edit(dir, func(s *orcatest.State) {
		w := s.Workers[dispatch]
		switch what {
		case "prompt":
			// The agent asks for permission, which takes a person with
			// no-deny.
			waits = s.Do(dir, w, orcatest.Event{Approval: &orcatest.Approval{Tool: "Bash", Detail: arg(0), NoDeny: arg(1) == "no-deny"}})
		case "allow":
			w.Blocked = ""
		case "tokens":
			in, _ := strconv.ParseInt(arg(1), 10, 64)
			out, _ := strconv.ParseInt(arg(2), 10, 64)
			s.Do(dir, w, orcatest.Event{Transcript: []orcatest.Message{{ID: dispatch, Model: arg(0), Input: in, Output: out}}})
		case "close":
			w.Gone = true
		}
	})
	for waits != "" {
		w := orcatest.Read(dir).Workers[dispatch]
		if w.Blocked == "" && w.Refused {
			return errors.New("refused")
		}
		if w.Blocked == "" {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil
}

// orcaShow prints the workers in the order they started.
func orcaShow(dir string) {
	s := orcatest.Read(dir)
	for _, id := range s.Order {
		w := s.Workers[id]
		kind := "started"
		if w.Start["to"] != "" {
			kind = "follow-up of " + w.Start["to"]
		}
		released := ""
		if w.Released {
			released = ", released"
		}
		fmt.Printf("%s %s: %s, %s%s\n", id, w.Title, kind, w.State, released)
	}
}
