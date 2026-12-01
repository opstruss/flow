// Command fake-services plays, for the scripts of tests, the services that
// the flow calls, so that a script runs the program as it is, with the real
// OpsTruss, and without an account:
//
//	fake-services port                          a free port of this machine
//	fake-services init <dir> <config>           the data of the services, for the team of opstruss-flow.yaml, as Linear makes one
//	fake-services serve <dir>                   the services, behind the proxy of <dir>/proxy
//	fake-services team <dir> [edit]...          shows the team, or edits it: label=<name> of the workspace, name:<state>=<name>,
//	                                            place:<state>=<position>, gone:<state>
//	fake-services issue <dir> <key> [edit]...   adds an issue, or edits one: state=<key>, +<label>, -<label>, blocked=<key>,
//	                                            title=<text>, body=<text>, comment=<text>, archived
//	fake-services show <dir> <key>              an issue: its state, labels, and comments
//	fake-services limit <dir> <seconds>         the quota of the tracker refuses its next call
//	fake-services repo <dir> <repo> <edit>...   edits a repository on GitHub: check=<name>:<state>, strict, dismiss, public,
//	                                            approvals=<n>, members=<a>,<b>; or a pull request: comment#<n>=<by>:<text>,
//	                                            thread#<n>=<by>:<path>:<line>:<text>, state#<n>=CLOSED
//	fake-services pulls <dir> <repo>            the pull requests of a repository, with their reviews
//	fake-services specify <argument>...         a command of specify, of spec-kit, in the working directory
//	fake-services guard <workspace>             waits for a signal, and stops the daemon of the workspace
//	fake-services orca <dir> <argument>...      a command of orca, whose workers run the program agent of dir
//	fake-services orca-agent <dir> <worker>     the agent of a worker
//	fake-services orca-worker <dir> <worker> <what> [argument]...
//	                                            what an agent does, prompt and tokens, or a person, allow and close
//	fake-services orca-show <dir>               the workers
//	fake-services orca-app <dir> down|up        the app ends, or runs again
//
// The proxy answers for the hosts of the services with certificates of
// <dir>/ca.pem, so a program that has HTTPS_PROXY and SSL_CERT_FILE set to
// them calls the services by their own URLs.
package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/opstruss/flow/internal/config"
	"github.com/opstruss/flow/internal/git"
	"github.com/opstruss/flow/internal/runner/orca/orcatest"
	"github.com/opstruss/flow/internal/skill/speckit"
	"github.com/opstruss/flow/internal/tracker/linear/lineartest"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("fake-services: ")
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("no command")
	}
	cmd, args := args[0], args[1:]
	need := map[string]int{"init": 2, "serve": 1, "team": 1, "issue": 2, "show": 2, "limit": 2, "specify": 1, "guard": 1,
		"repo": 3, "pulls": 2, "orca": 1, "orca-agent": 2, "orca-worker": 3, "orca-show": 1, "orca-app": 2}[cmd]
	if len(args) < need {
		return fmt.Errorf("%s takes %d arguments", cmd, need)
	}
	switch cmd {
	case "port":
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		fmt.Println(l.Addr().(*net.TCPAddr).Port)
		return l.Close()
	case "init":
		return initData(args[0], args[1])
	case "serve":
		return serve(args[0])
	case "team":
		return change(args[0], func(d *lineartest.Data) error { return team(d, args[1:]) })
	case "issue":
		return change(args[0], func(d *lineartest.Data) error { return edit(d, args[1], args[2:]) })
	case "show":
		return change(args[0], func(d *lineartest.Data) error { return show(d, args[1]) })
	case "limit":
		n, err := strconv.Atoi(args[1])
		if err != nil {
			return err
		}
		return change(args[0], func(d *lineartest.Data) error {
			d.Failures = append(d.Failures, lineartest.Limited(n))
			return nil
		})
	case "repo":
		return editRepo(args[0], args[1], args[2:])
	case "pulls":
		return showPulls(args[0], args[1])
	case "specify":
		return specify(args)
	case "guard":
		return guard(args[0])
	case "orca":
		return orca(args[0], args[1:])
	case "orca-agent":
		return orcaAgent(args[0], args[1])
	case "orca-worker":
		return orcaWorker(args[0], args[1], args[2], args[3:])
	case "orca-show":
		orcaShow(args[0])
		return nil
	case "orca-app":
		orcatest.Edit(args[0], func(s *orcatest.State) { s.Down = args[1] == "down" })
		return nil
	}
	return fmt.Errorf("no command %s", cmd)
}

func initData(dir, file string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	cfg, err := config.LoadYAML(b)
	if err != nil {
		return err
	}
	if err := save(dir, lineartest.Fresh(cfg.Tracker.Team)); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Repos)) {
		owner, repo, err := config.ParseRepoURL(cfg.Repos[name].URL)
		if err != nil {
			return err
		}
		if err := initRepo(filepath.Join(dir, "git", owner, repo+".git")); err != nil {
			return err
		}
	}
	return initGitHub(dir, cfg)
}

// initRepo makes a repository on GitHub, with one commit on main.
func initRepo(path string) error {
	ctx := context.Background()
	person := path + ".person"
	if err := os.MkdirAll(person, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(person, "README.md"), []byte("# App\n"), 0o600); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"init", "--quiet", "--bare", "--initial-branch=main", path},
		{"init", "--quiet", "--initial-branch=main"},
		{"add", "."},
		{"-c", "user.name=A Person", "-c", "user.email=person@example.invalid", "commit", "--quiet", "-m", "start"},
		{"push", "--quiet", path, "main"},
	} {
		if _, err := (git.Git{Dir: person}).Run(ctx, args...); err != nil {
			return err
		}
	}
	return nil
}

func save(dir string, data lineartest.Data) error {
	b, err := json.Marshal(data, jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "linear.json.new")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "linear.json"))
}

// change changes the data of the services, which one process does at a
// time.
func change(dir string, fn func(d *lineartest.Data) error) error {
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(dir, "linear.json"))
	if err != nil {
		return err
	}
	var data lineartest.Data
	if err := json.Unmarshal(b, &data); err != nil {
		return err
	}
	if err := fn(&data); err != nil {
		return err
	}
	return save(dir, data)
}

// keyOf is the key that a state with the name has in the file.
func keyOf(name string) string { return strings.ReplaceAll(strings.ToLower(name), " ", "_") }

// stateOf is the place of the state with the key.
func stateOf(d *lineartest.Data, key string) (int, error) {
	if i := slices.IndexFunc(d.States, func(st lineartest.State) bool { return keyOf(st.Name) == key }); i >= 0 {
		return i, nil
	}
	return 0, fmt.Errorf("the team has no state %s", key)
}

// team shows the team, or changes it, as a person does.
func team(d *lineartest.Data, edits []string) error {
	for _, e := range edits {
		what, value, _ := strings.Cut(e, "=")
		if what == "label" {
			d.Last++
			d.Labels = append(d.Labels, lineartest.Label{ID: fmt.Sprintf("label-%d", d.Last), Name: value, Workspace: true})
			continue
		}
		what, key, _ := strings.Cut(what, ":")
		i, err := stateOf(d, key)
		if err != nil {
			return err
		}
		switch what {
		case "name":
			d.States[i].Name = value
		case "place":
			if d.States[i].Position, err = strconv.ParseFloat(value, 64); err != nil {
				return err
			}
		case "gone":
			d.States = slices.Delete(d.States, i, i+1)
		default:
			return fmt.Errorf("no edit %s of the team", what)
		}
	}
	if len(edits) > 0 {
		return nil
	}
	for _, st := range d.InOrder() {
		fmt.Printf("state %s, %s\n", st.Name, st.Type)
	}
	var labels []string
	for _, l := range d.Labels {
		group := ""
		for _, g := range d.Groups {
			if g.ID == l.Group {
				group = g.Name + ":"
			}
		}
		if l.Workspace {
			group = "of the workspace, "
		}
		labels = append(labels, "label "+group+l.Name)
	}
	slices.Sort(labels)
	fmt.Println(strings.Join(labels, "\n"))
	return nil
}

// edit adds an issue, or changes one, as a person does.
func edit(d *lineartest.Data, key string, edits []string) error {
	is := d.Issue(key)
	if is == nil {
		is = d.Add(key, "Inbox")
	}
	for _, e := range edits {
		name, value, _ := strings.Cut(e, "=")
		switch {
		case name == "state":
			i, err := stateOf(d, value)
			if err != nil {
				return err
			}
			is.State = d.States[i].ID
		case name == "blocked":
			is.BlockedBy = append(is.BlockedBy, value)
		case name == "title":
			is.Title = value
		case name == "body":
			is.Body = value
		case name == "comment":
			d.Comments = append(d.Comments, &lineartest.Comment{ID: fmt.Sprintf("person-%d", len(d.Comments)), Issue: key, Author: "Ann", Body: value, At: time.Now().UTC()})
		case name == "archived":
			is.Archived = true
		case strings.HasPrefix(e, "+"):
			// A group takes one label.
			id := d.LabelID(e[1:])
			groupOf := func(id string) string {
				for _, l := range d.Labels {
					if l.ID == id {
						return l.Group
					}
				}
				return ""
			}
			group := groupOf(id)
			is.Labels = append(slices.DeleteFunc(is.Labels, func(l string) bool { return l == id || group != "" && groupOf(l) == group }), id)
		case strings.HasPrefix(e, "-"):
			id := d.LabelID(e[1:])
			is.Labels = slices.DeleteFunc(is.Labels, func(l string) bool { return l == id })
		default:
			return fmt.Errorf("no edit %s", e)
		}
	}
	return nil
}

func show(d *lineartest.Data, key string) error {
	is := d.Issue(key)
	if is == nil {
		return fmt.Errorf("no issue %s", key)
	}
	fmt.Printf("state %s\nlabels %s\n", keyOf(d.StateName(is)), strings.Join(d.LabelNames(is), " "))
	for _, c := range d.CommentsOf(key) {
		fmt.Printf("comment, %d edits:\n%s\n", c.Edits, c.Body)
	}
	return nil
}

// specify plays specify: init and integration install make the skills of an
// integration, and what those share.
func specify(args []string) error {
	kind, skills := "", map[string]string{"claude": ".claude/skills", "codex": ".agents/skills"}
	for i, a := range args {
		if (a == "--integration" || a == "install" || a == "upgrade") && i+1 < len(args) {
			kind = args[i+1]
		}
	}
	if skills[kind] == "" {
		return fmt.Errorf("specify %s", strings.Join(args, " "))
	}
	files := map[string]string{".specify/scripts/bash/common.sh": "#!/bin/sh\n"}
	for _, name := range []string{"spec", "plan", "tasks"} {
		files[".specify/templates/"+name+"-template.md"] = "# " + name + "\n"
	}
	for _, name := range speckit.Skills {
		files[filepath.Join(skills[kind], name, "SKILL.md")] = name + "\n"
	}
	const state = ".specify/integration.json"
	var in struct {
		Version   string   `json:"version"`
		Installed []string `json:"installed_integrations"`
	}
	if b, err := os.ReadFile(state); err == nil {
		if err := json.Unmarshal(b, &in); err != nil {
			return err
		}
	}
	in.Version, in.Installed = "1.4.5", append(slices.DeleteFunc(in.Installed, func(k string) bool { return k == kind }), kind)
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	files[state] = string(b)
	for name, text := range files {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			return err
		}
	}
	fmt.Println("Project ready.")
	return nil
}

// guard stops the daemon of a workspace when the script ends, also one that
// failed. A trap of sh would not do: what runs in the background of a shell
// ignores SIGINT, and a trap cannot change that.
func guard(workspace string) error {
	<-stopped()
	cmd := exec.Command("opstruss", "-C", workspace, "stop")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// stopped gets the signal that ends the process, also in the background of
// a shell.
func stopped() <-chan os.Signal {
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt, syscall.SIGTERM)
	return c
}

// hosts are the services, each by the host of its URL.
func hosts(dir string) map[string]http.Handler {
	return map[string]http.Handler{
		"api.linear.app": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := httptest.NewRecorder()
			err := change(dir, func(d *lineartest.Data) error {
				s := lineartest.New(*d)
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
		}),
		"api.github.com": githubAPI(dir),
		"github.com": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Every repository is private: a request without a token gets
			// what GitHub gives it.
			user, token, ok := r.BasicAuth()
			if !ok || user != "x-access-token" || !strings.HasPrefix(token, "ghp_") {
				w.Header().Set("WWW-Authenticate", `Basic realm="GitHub"`)
				http.Error(w, "no token", http.StatusUnauthorized)
				return
			}
			if !member(dir, token, r.URL.Path) {
				http.Error(w, "Repository not found.", http.StatusNotFound)
				return
			}
			(&cgi.Handler{Path: filepath.Join(gitExecPath(), "git-http-backend"), Dir: dir,
				Env: []string{"GIT_PROJECT_ROOT=" + filepath.Join(dir, "git"), "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=" + token}}).ServeHTTP(w, r)
		}),
	}
}

// gitExecPath is where the programs of git are.
func gitExecPath() string {
	out, err := (git.Git{}).Run(context.Background(), "--exec-path")
	if err != nil {
		log.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// serve serves the services until the process ends.
func serve(dir string) error {
	end := stopped()
	go func() {
		<-end
		os.Exit(0)
	}()
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	services := hosts(dir)
	ca, err := newCA()
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "ca.pem"), ca.pem, 0o600); err != nil {
		return err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	tunnels := &tunnels{conns: make(chan net.Conn), addr: l.Addr()}
	inner := &http.Server{ReadHeaderTimeout: time.Minute, TLSConfig: &tls.Config{GetCertificate: ca.certificate},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if h := services[r.Host]; h != nil {
				h.ServeHTTP(w, r)
				return
			}
			http.Error(w, "no service at "+r.Host, http.StatusBadGateway)
		})}
	go func() { log.Fatal(inner.ServeTLS(tunnels, "", "")) }()
	proxy := &http.Server{ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if r.Method != http.MethodConnect || !ok {
			http.Error(w, "this is a proxy for https", http.StatusBadRequest)
			return
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			return
		}
		if _, err := conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
			_ = conn.Close()
			return
		}
		tunnels.conns <- conn
	})}
	// The address goes to its file at last, which a script waits for.
	tmp := filepath.Join(dir, "proxy.new")
	if err := os.WriteFile(tmp, []byte("http://"+l.Addr().String()+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, "proxy")); err != nil {
		return err
	}
	return proxy.Serve(l)
}

// tunnels is the listener of the connections that the proxy opened.
type tunnels struct {
	conns chan net.Conn
	addr  net.Addr
}

func (t *tunnels) Accept() (net.Conn, error) { return <-t.conns, nil }
func (t *tunnels) Close() error              { return nil }
func (t *tunnels) Addr() net.Addr            { return t.addr }

// authority signs a certificate for each host that a client asks for.
type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newCA() (*authority, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fake-services"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
		return nil, err
	}
	return &authority{cert: cert, key: key, pem: b.Bytes()}, nil
}

func (a *authority) certificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: hello.ServerName},
		DNSNames: []string{hello.ServerName}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, a.cert, &key.PublicKey, a.key)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}
