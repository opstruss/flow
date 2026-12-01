package git

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCanPush(t *testing.T) {
	code, says := 0, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, token, _ := r.BasicAuth()
		if r.Method != http.MethodGet || r.URL.String() != "/acme/app.git/info/refs?service=git-receive-pack" || user != "x-access-token" || token != "t" {
			t.Errorf("%s %s as %s %s", r.Method, r.URL, user, token)
		}
		if code != 0 {
			http.Error(w, says, code)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	for _, tt := range []struct {
		code   int
		says   string
		err    string
		access bool
	}{
		{0, "", "", true},
		{403, "Permission to acme/app.git denied to reviewer.", "no access to push: HTTP 403: Permission to acme/app.git denied to reviewer.", false},
		{404, "Repository not found.", "no access to push: HTTP 404: Repository not found.", false},
		{401, "Invalid username or token.", "no access to push: HTTP 401: Invalid username or token.", false},
		{503, "down", "HTTP 503: down", true},
		{403, strings.Repeat("x", 1000), "no access to push: HTTP 403: " + strings.Repeat("x", 500), false},
	} {
		code, says = tt.code, tt.says
		err := CanPush(ctx, srv.URL+"/acme/app.git", "t")
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != tt.err || errors.Is(err, ErrNoPush) == tt.access {
			t.Errorf("%d: %q, %v", tt.code, got, errors.Is(err, ErrNoPush))
		}
	}
	srv.Close()
	if err := CanPush(ctx, srv.URL+"/acme/app.git", "t"); err == nil || errors.Is(err, ErrNoPush) {
		t.Errorf("a server that is gone: %v", err)
	}
}
