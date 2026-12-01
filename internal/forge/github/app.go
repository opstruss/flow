package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json/v2"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// App is a GitHub App, by its id and its private key, at URL or API.
type App struct {
	URL  string
	ID   int64
	Key  string
	HTTP *http.Client
	now  func() time.Time
}

// Token is a token for GitHub.
type Token struct {
	Text string `json:"token"`
	// Permissions are those of a token of an app, as contents: write. GitHub
	// does not tell those of another one.
	Permissions map[string]string `json:"permissions"`
}

// Token makes a token of an installation of the app, which GitHub takes for
// an hour.
func (a App) Token(ctx context.Context, installation int64) (Token, error) {
	jwt, err := a.jwt()
	if err != nil {
		return Token{}, err
	}
	c := &Client{URL: a.URL, HTTP: a.HTTP, Token: jwt}
	var out Token
	path := fmt.Sprintf("/app/installations/%d/access_tokens", installation)
	if err := c.call(ctx, http.MethodPost, path, map[string]any{}, true, &out); err != nil {
		return Token{}, err
	}
	if out.Text == "" {
		return Token{}, errors.New("github: the answer holds no token of the installation")
	}
	return out, nil
}

// jwt is what the app says of itself, signed with its key.
func (a App) jwt() (string, error) {
	key, err := parseKey(a.Key)
	if err != nil {
		return "", err
	}
	now := time.Now()
	if a.now != nil {
		now = a.now()
	}
	part := func(v any) (string, error) {
		b, err := json.Marshal(v, json.Deterministic(true))
		return base64.RawURLEncoding.EncodeToString(b), err
	}
	head, err := part(map[string]string{"alg": "RS256", "typ": "JWT"})
	if err != nil {
		return "", err
	}
	// The clocks of two machines differ, and GitHub takes ten minutes at
	// most.
	claims, err := part(map[string]int64{"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(8 * time.Minute).Unix(), "iss": a.ID})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(head + "." + claims))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return head + "." + claims + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// parseKey reads the private key of an app, as GitHub gives it. Its lines
// may be written with \n, as in a variable that holds one line.
func parseKey(text string) (*rsa.PrivateKey, error) {
	if !strings.Contains(text, "\n") {
		text = strings.ReplaceAll(text, `\n`, "\n")
	}
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, errors.New("github: the private key of the app is not PEM")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	any, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("github: the private key of the app is none that this version reads")
	}
	key, ok := any.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("github: the private key of the app is not RSA")
	}
	return key, nil
}
