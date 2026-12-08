// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

// Command authcode backs the "OAuth2 authorization code" section of the
// doc-site "Client / Authentication" page.
//
// It runs the authorization code flow (RFC 6749 §4.1) with PKCE (RFC 7636)
// and a loopback redirect (RFC 8252), using the standard library only. The
// token from the code exchange then feeds a [credentials.Cache], which
// refreshes it with [credentials.RefreshToken].
//
// The runtime does not offer this flow as a helper: the example shows how to
// build it on top of [credentials.Source].
//
// `go run .` is a no-op. Pass `login` to run the flow against the
// authorization server configured in the constants below.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/go-openapi/runtime/client"
	"github.com/go-openapi/runtime/client/credentials"
)

// --- Stubs (excluded from rendered snippets) ------------------------

// The authorization server and client registration. Replace them with
// your own.
const (
	authURL  = "https://auth.example.com/authorize"
	tokenURL = "https://auth.example.com/token" //nolint:gosec // G101: a URL, not a credential
	clientID = "demo-client"
)

const (
	callbackPath      = "/callback"
	readHeaderTimeout = 5 * time.Second
	maxTokenResponse  = 1 << 20
)

// saveRefreshToken stands in for persisting a rotated refresh token.
func saveRefreshToken(string) {}

// openBrowser stands in for launching the user's browser.
func openBrowser(authURL string) error {
	_, err := fmt.Fprintln(os.Stderr, "Open this URL to sign in:", authURL)

	return err
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "login" {
		if err := run(context.Background()); err != nil {
			log.Fatal(err)
		}
	}
}

// --- Snippets -------------------------------------------------------

func run(ctx context.Context) error {
	// snippet:authCodeLogin
	cfg := AuthCodeConfig{
		AuthURL:  authURL,
		TokenURL: tokenURL,
		ClientID: clientID,
		Scopes:   []string{"openid", "offline_access"},
		Open:     openBrowser,
	}

	// Login blocks until the user signs in, or ctx is done.
	src, err := Login(ctx, cfg)
	if err != nil {
		return err
	}

	rt := client.New("api.example.com", "/v1", []string{"https"})
	rt.DefaultAuthentication = credentials.OAuth2(credentials.New(src))
	// endsnippet:authCodeLogin

	_ = rt

	return nil
}

// AuthCodeConfig configures [Login].
type AuthCodeConfig struct {
	AuthURL      string
	TokenURL     string
	ClientID     string
	ClientSecret string // empty for a public client
	Scopes       []string

	// Open sends the user to the authorization URL, usually by launching a
	// browser.
	Open func(authURL string) error

	// HTTPClient defaults to [http.DefaultClient].
	HTTPClient *http.Client
}

// snippet:authCodeSource

// Login runs the authorization code flow and returns a token source.
//
// The source returns the token from the code exchange on its first call.
// Later calls refresh it with [credentials.RefreshToken].
func Login(ctx context.Context, cfg AuthCodeConfig) (credentials.Source[credentials.Token], error) {
	verifier, state := randomString(), randomString()

	code, redirectURI, err := authorize(ctx, cfg, verifier, state)
	if err != nil {
		return nil, err
	}

	first, err := exchange(ctx, cfg, code, verifier, redirectURI)
	if err != nil {
		return nil, err
	}

	refresh := credentials.RefreshToken(credentials.RefreshTokenConfig{
		TokenURL:     cfg.TokenURL,
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		RefreshToken: first.RefreshToken,
		OnRotate:     func(t credentials.Token) { saveRefreshToken(t.RefreshToken) },
		HTTPClient:   cfg.HTTPClient,
	})

	// A credentials.Cache calls its source from one goroutine at a time,
	// so pending needs no lock.
	pending := &first

	return func(ctx context.Context) (credentials.Token, time.Time, error) {
		if pending != nil {
			t := *pending
			pending = nil

			return t, t.Expiry, nil
		}

		return refresh(ctx)
	}, nil
}

// endsnippet:authCodeSource

// authorize listens on a loopback port, sends the user to the authorization
// URL, and waits for the redirect carrying the code.
func authorize(ctx context.Context, cfg AuthCodeConfig, verifier, state string) (code, redirectURI string, err error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", err
	}
	redirectURI = "http://" + ln.Addr().String() + callbackPath

	type result struct {
		code string
		err  error
	}
	results := make(chan result, 1)

	srv := &http.Server{
		ReadHeaderTimeout: readHeaderTimeout,
		Handler: http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
			if req.URL.Path != callbackPath {
				http.NotFound(rw, req)
				return
			}

			q := req.URL.Query()
			var res result
			switch {
			case q.Get("state") != state:
				res.err = errors.New("authorization: state mismatch")
			case q.Get("error") != "":
				res.err = fmt.Errorf("authorization: %s: %s", q.Get("error"), q.Get("error_description"))
			case q.Get("code") == "":
				res.err = errors.New("authorization: no code in the redirect")
			default:
				res.code = q.Get("code")
			}

			select {
			case results <- res:
			default: // a second redirect: keep the first result
			}

			if res.err != nil {
				http.Error(rw, res.err.Error(), http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(rw, "Signed in. You can close this window.\n")
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	authorization, err := url.Parse(cfg.AuthURL)
	if err != nil {
		return "", "", err
	}
	challenge := sha256.Sum256([]byte(verifier))
	query := authorization.Query()
	query.Set("response_type", "code")
	query.Set("client_id", cfg.ClientID)
	query.Set("redirect_uri", redirectURI)
	query.Set("state", state)
	query.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:]))
	query.Set("code_challenge_method", "S256")
	if len(cfg.Scopes) > 0 {
		query.Set("scope", strings.Join(cfg.Scopes, " "))
	}
	authorization.RawQuery = query.Encode()

	if err := cfg.Open(authorization.String()); err != nil {
		return "", "", err
	}

	select {
	case res := <-results:
		return res.code, redirectURI, res.err
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
}

// exchange trades the code for a token (RFC 6749 §4.1.3).
func exchange(ctx context.Context, cfg AuthCodeConfig, code, verifier, redirectURI string) (credentials.Token, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {cfg.ClientID},
		"code_verifier": {verifier},
	}
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return credentials.Token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return credentials.Token{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenResponse))
	if err != nil {
		return credentials.Token{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return credentials.Token{}, fmt.Errorf("token exchange: status %d: %s", resp.StatusCode, body)
	}

	var tr struct {
		AccessToken  string `json:"access_token"`  //nolint:tagliatelle // RFC 6749 §5.1 field name
		TokenType    string `json:"token_type"`    //nolint:tagliatelle // RFC 6749 §5.1 field name
		RefreshToken string `json:"refresh_token"` //nolint:tagliatelle // RFC 6749 §5.1 field name
		ExpiresIn    int64  `json:"expires_in"`    //nolint:tagliatelle // RFC 6749 §5.1 field name
	}
	if err := json.Unmarshal(body, &tr); err != nil {
		return credentials.Token{}, fmt.Errorf("token exchange: %w", err)
	}
	if tr.AccessToken == "" {
		return credentials.Token{}, errors.New("token exchange: no access_token in the response")
	}

	t := credentials.Token{AccessToken: tr.AccessToken, TokenType: tr.TokenType, RefreshToken: tr.RefreshToken}
	if tr.ExpiresIn > 0 {
		t.Expiry = time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second)
	}

	return t, nil
}

// randomString returns 256 random bits, base64url-encoded: 43 characters, a
// valid PKCE code verifier (RFC 7636 §4.1).
func randomString() string {
	b := make([]byte, 32) //nolint:mnd // 256 bits
	_, _ = rand.Read(b)   // crypto/rand.Read never fails

	return base64.RawURLEncoding.EncodeToString(b)
}
