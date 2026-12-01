package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/forge/github/githubtest"
)

// initGitHub makes the data of GitHub for the repositories of the file. A
// token is of the account after ghp_, as ghp_author, and every commit has
// one check, which passed.
func initGitHub(dir string, cfg *config.Config) error {
	data := githubtest.Data{Logins: map[string]string{}}
	for _, login := range []string{"author", "reviewer"} {
		data.Logins["ghp_"+login] = login
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Repos)) {
		owner, repo, err := config.ParseRepoURL(cfg.Repos[name].URL)
		if err != nil {
			return err
		}
		data.Repos = append(data.Repos, &githubtest.Repo{Owner: owner, Name: repo, Members: []string{"author", "reviewer", "ann"},
			Checks: map[string][]githubtest.Check{"*": {{Name: "test", State: "success"}}}})
	}
	return saveGitHub(dir, data)
}

func saveGitHub(dir string, data githubtest.Data) error {
	b, err := json.Marshal(data, jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "github.json.new")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "github.json"))
}

// changeGitHub changes the data of GitHub, which one process does at a time.
func changeGitHub(dir string, fn func(d *githubtest.Data) error) error {
	lock, err := os.OpenFile(filepath.Join(dir, "github.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(dir, "github.json"))
	if err != nil {
		return err
	}
	var data githubtest.Data
	if err := json.Unmarshal(b, &data); err != nil {
		return err
	}
	if err := fn(&data); err != nil {
		return err
	}
	return saveGitHub(dir, data)
}

// member reports whether the account of a token belongs to the repository of
// a path, as /acme/app.git/info/refs.
func member(dir, token, path string) bool {
	is := false
	err := changeGitHub(dir, func(d *githubtest.Data) error {
		parts := strings.Split(path, "/")
		if len(parts) > 2 {
			r := d.Repo(parts[1], strings.TrimSuffix(parts[2], ".git"))
			is = r != nil && slices.Contains(r.Members, d.Logins[token])
		}
		return nil
	})
	return err == nil && is
}

// githubAPI answers the calls of the API of GitHub.
func githubAPI(dir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		err := changeGitHub(dir, func(d *githubtest.Data) error {
			s := githubtest.New(dir, *d)
			s.ServeHTTP(rec, r)
			*d = s.Data()
			return nil
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		maps.Copy(w.Header(), rec.Header())
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	})
}

// editRepo changes a repository, or a pull request of it, as a person does.
func editRepo(dir, repo string, edits []string) error {
	return changeGitHub(dir, func(d *githubtest.Data) error {
		owner, name, _ := strings.Cut(repo, "/")
		r := d.Repo(owner, name)
		if r == nil {
			return fmt.Errorf("no repository %s", repo)
		}
		for _, e := range edits {
			what, value, _ := strings.Cut(e, "=")
			what, number, _ := strings.Cut(what, "#")
			if number == "" {
				if err := editRepository(r, what, value); err != nil {
					return err
				}
				continue
			}
			n, err := strconv.Atoi(number)
			if err != nil {
				return err
			}
			p := r.Pull(n)
			if p == nil {
				return fmt.Errorf("no pull request %d of %s", n, repo)
			}
			if err := editPull(d, p, what, value); err != nil {
				return err
			}
		}
		return nil
	})
}

func editRepository(r *githubtest.Repo, what, value string) (err error) {
	switch what {
	case "check":
		name, state, _ := strings.Cut(value, ":")
		checks := slices.DeleteFunc(r.Checks["*"], func(c githubtest.Check) bool { return c.Name == name })
		if state != "" {
			checks = append(checks, githubtest.Check{Name: name, State: state, Says: "what " + name + " says"})
		}
		r.Checks["*"] = checks
	case "strict":
		r.Strict = value != "no"
	case "dismiss":
		r.Dismiss = value != "no"
	case "public":
		r.Public = value != "no"
	case "approvals":
		r.Approvals, err = strconv.Atoi(value)
	case "members":
		r.Members = strings.Split(value, ",")
	default:
		return fmt.Errorf("no edit %s of a repository", what)
	}
	return err
}

func editPull(d *githubtest.Data, p *githubtest.Pull, what, value string) error {
	by, text, _ := strings.Cut(value, ":")
	said := githubtest.Comment{Author: by, Body: text, At: time.Now().UTC()}
	switch what {
	case "comment":
		p.Comments = append(p.Comments, &said)
	case "thread":
		// <by>:<path>:<line>:<text>
		parts := strings.SplitN(text, ":", 3)
		if len(parts) != 3 {
			return fmt.Errorf("thread takes <by>:<path>:<line>:<text>")
		}
		line, err := strconv.Atoi(parts[1])
		if err != nil {
			return err
		}
		said.Body = parts[2]
		p.Threads = append(p.Threads, &githubtest.Thread{ID: d.ID("PRRT"), Path: parts[0], Line: line, Comments: []*githubtest.Comment{&said}})
	case "state":
		p.State = value
	default:
		return fmt.Errorf("no edit %s of a pull request", what)
	}
	return nil
}

// showPulls shows the pull requests of a repository.
func showPulls(dir, repo string) error {
	return changeGitHub(dir, func(d *githubtest.Data) error {
		owner, name, _ := strings.Cut(repo, "/")
		r := d.Repo(owner, name)
		if r == nil {
			return fmt.Errorf("no repository %s", repo)
		}
		for _, p := range r.Pulls {
			fmt.Printf("#%d %s by %s, %s into %s\n%s\n%s\n", p.Number, strings.ToLower(p.State), p.Author, p.Head, p.Base, p.Title, p.Body)
			for _, rv := range p.Reviews {
				fmt.Printf("review %s by %s: %s\n", strings.ToLower(rv.State), rv.Author, rv.Body)
			}
			for _, t := range p.Threads {
				fmt.Printf("thread %s %s:%d resolved %v\n", t.ID, t.Path, t.Line, t.Resolved)
				for _, c := range t.Comments {
					fmt.Printf("- %s: %s\n", c.Author, c.Body)
				}
			}
		}
		return nil
	})
}
