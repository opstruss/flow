// Package linear is the tracker Linear, through its GraphQL API.
package linear

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// API is the GraphQL endpoint of Linear.
const API = "https://api.linear.app/graphql"

// Client calls the API of Linear with one credential.
type Client struct {
	// URL is API, or a fake of it in tests.
	URL string
	// Key is an API key, sent as it is, or an OAuth token, sent as Bearer
	// when Bearer is true.
	Key    string
	Bearer bool
	HTTP   *http.Client
	// now is the clock, for tests.
	now func() time.Time
}

// Error is an answer of the API with errors.
type Error struct {
	Status int
	// Code is extensions.code of the first error, as RATELIMITED.
	Code     string
	Messages []string
	// Wait is how long to wait before the next call, for RATELIMITED.
	Wait time.Duration
}

func (e *Error) Error() string {
	msg := strings.Join(e.Messages, "; ")
	if e.Code != "" {
		return fmt.Sprintf("linear: %s: %s", e.Code, msg)
	}
	return "linear: " + msg
}

// codeRateLimited is the code of a call that the quota of the user or the
// app behind the credential refused.
const codeRateLimited = "RATELIMITED"

// codeForbidden is the code of a call that the credential has no right to.
const codeForbidden = "FORBIDDEN"

// RetryAfter gives how long to wait after a call that the quota refused.
func (e *Error) RetryAfter() (time.Duration, bool) { return e.Wait, e.Code == codeRateLimited }

// ErrRateLimited is the error of a call that the quota refused.
var ErrRateLimited = errors.New("linear: the rate limit of the credential is used up")

// Is makes errors.Is(err, ErrRateLimited) true for RATELIMITED.
func (e *Error) Is(target error) bool { return target == ErrRateLimited && e.Code == codeRateLimited }

// Do runs a query or mutation, and decodes its data into out.
func (c *Client) Do(ctx context.Context, query string, vars map[string]any, out any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	url := c.URL
	if url == "" {
		url = API
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	auth := c.Key
	if c.Bearer {
		auth = "Bearer " + c.Key
	}
	req.Header.Set("Authorization", auth)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: time.Minute}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("linear: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("linear: %w", err)
	}
	var answer struct {
		Data   jsontext.Value `json:"data"`
		Errors []struct {
			Message    string `json:"message"`
			Extensions struct {
				Code string `json:"code"`
			} `json:"extensions"`
		} `json:"errors"`
	}
	e := &Error{Status: resp.StatusCode}
	if err := json.Unmarshal(raw, &answer); err != nil {
		e.Messages = []string{fmt.Sprintf("HTTP %d: %.200s", resp.StatusCode, raw)}
	}
	for _, ge := range answer.Errors {
		e.Messages = append(e.Messages, ge.Message)
		if e.Code == "" {
			e.Code = ge.Extensions.Code
		}
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		e.Code = codeRateLimited
	}
	if e.Code == codeRateLimited {
		e.Wait = c.wait(resp.Header)
	}
	if len(e.Messages) == 0 && resp.StatusCode != http.StatusOK {
		e.Messages = []string{fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	if len(e.Messages) > 0 {
		return e
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(answer.Data, out); err != nil {
		return fmt.Errorf("linear: an answer that this version does not read: %w", err)
	}
	return nil
}

// The bounds of a wait for the quota, which Linear fills again all the
// time, over an hour.
const (
	waitLeast   = 30 * time.Second
	waitDefault = 5 * time.Minute
	waitMost    = time.Hour
)

// wait is how long an answer that the quota refused asks to wait: its
// Retry-After in seconds, or the first of its resets, in milliseconds of
// the epoch.
func (c *Client) wait(h http.Header) time.Duration {
	d := time.Duration(0)
	if s, err := strconv.Atoi(h.Get("Retry-After")); err == nil && s > 0 {
		d = time.Duration(s) * time.Second
	}
	now := time.Now
	if c.now != nil {
		now = c.now
	}
	for _, name := range []string{"X-RateLimit-Requests-Reset", "X-RateLimit-Complexity-Reset", "X-RateLimit-Endpoint-Requests-Reset"} {
		if ms, err := strconv.ParseInt(h.Get(name), 10, 64); err == nil && d <= 0 {
			d = time.UnixMilli(ms).Sub(now()).Round(time.Second)
		}
	}
	if d <= 0 {
		d = waitDefault
	}
	return min(max(d, waitLeast), waitMost)
}
