package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ErrNoPush is the error of a push that the other side does not let in.
var ErrNoPush = errors.New("no access to push")

// CanPush checks that a token may push to the repository at url, which is
// over HTTP. It asks for what a push asks for first, and pushes nothing. The
// error is ErrNoPush when it may not.
func CanPush(ctx context.Context, url, token string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(url, "/")+"/info/refs?service=git-receive-pack", nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "opstruss-flow")
	req.SetBasicAuth("x-access-token", token)
	resp, err := (&http.Client{Timeout: time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	says, err := io.ReadAll(io.LimitReader(resp.Body, 500))
	if err != nil {
		return err
	}
	text := strings.TrimSpace(strings.ToValidUTF8(string(says), ""))
	if resp.StatusCode >= http.StatusInternalServerError {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, text)
	}
	return fmt.Errorf("%w: HTTP %d: %s", ErrNoPush, resp.StatusCode, text)
}
