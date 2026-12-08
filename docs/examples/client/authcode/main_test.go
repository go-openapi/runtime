// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"

	"github.com/go-openapi/runtime/client/credentials"
)

const (
	issuedCode     = "the-code"
	refreshToken   = "refresh-1"
	firstAccess    = "access-1"
	refreshedToken = "access-2"

	grantCode    = "authorization_code"
	grantRefresh = "refresh_token"
)

// authServer is a fake authorization server. It issues one code, checks the
// PKCE verifier on exchange, and answers refresh requests.
type authServer struct {
	*httptest.Server

	mu        sync.Mutex
	challenge string
	redirect  string
	grants    []string
}

func newAuthServer(t *testing.T) *authServer {
	t.Helper()

	s := &authServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/authorize", s.authorize)
	mux.HandleFunc("/token", s.token)
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)

	return s
}

func (s *authServer) authorize(rw http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" {
		http.Error(rw, "bad authorization request", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	s.challenge = q.Get("code_challenge")
	s.redirect = q.Get("redirect_uri")
	s.mu.Unlock()

	back, _ := url.Parse(q.Get("redirect_uri"))
	back.RawQuery = url.Values{"code": {issuedCode}, "state": {q.Get("state")}}.Encode()
	http.Redirect(rw, req, back.String(), http.StatusFound) //nolint:gosec // G710: an authorization server redirects to redirect_uri by design
}

func (s *authServer) token(rw http.ResponseWriter, req *http.Request) {
	if err := req.ParseForm(); err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	grant := req.PostForm.Get("grant_type")
	s.grants = append(s.grants, grant)

	var access string
	switch grant {
	case grantCode:
		sum := sha256.Sum256([]byte(req.PostForm.Get("code_verifier")))
		if req.PostForm.Get("code") != issuedCode ||
			req.PostForm.Get("redirect_uri") != s.redirect ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != s.challenge {
			writeToken(rw, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
			return
		}
		access = firstAccess
	case grantRefresh:
		if req.PostForm.Get("refresh_token") != refreshToken {
			writeToken(rw, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
			return
		}
		access = refreshedToken
	default:
		writeToken(rw, http.StatusBadRequest, map[string]any{"error": "unsupported_grant_type"})
		return
	}

	writeToken(rw, http.StatusOK, map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"refresh_token": refreshToken,
		"expires_in":    3600,
	})
}

func writeToken(rw http.ResponseWriter, status int, body map[string]any) {
	b, err := json.Marshal(body)
	if err != nil {
		http.Error(rw, err.Error(), http.StatusInternalServerError)
		return
	}

	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_, _ = rw.Write(b)
}

// browser follows the authorization URL and its redirect to the loopback
// listener, like a user's browser would.
func browser(t *testing.T) func(string) error {
	t.Helper()

	return func(authURL string) error {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, authURL, nil)
		if err != nil {
			return err
		}

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}

		return resp.Body.Close()
	}
}

func TestLogin(t *testing.T) {
	srv := newAuthServer(t)

	src, err := Login(t.Context(), AuthCodeConfig{
		AuthURL:  srv.URL + "/authorize",
		TokenURL: srv.URL + "/token",
		ClientID: "cli",
		Scopes:   []string{"openid", "offline_access"},
		Open:     browser(t),
	})
	require.NoError(t, err)

	cache := credentials.New(src)

	tok, err := cache.Get(t.Context())
	require.NoError(t, err)
	assert.EqualT(t, firstAccess, tok.AccessToken, "the first call returns the exchanged token")

	cache.Invalidate()

	tok, err = cache.Get(t.Context())
	require.NoError(t, err)
	assert.EqualT(t, refreshedToken, tok.AccessToken, "later calls refresh")

	srv.mu.Lock()
	defer srv.mu.Unlock()
	assert.Equal(t, []string{grantCode, grantRefresh}, srv.grants)
}

func TestLogin_StateMismatch(t *testing.T) {
	srv := newAuthServer(t)

	// The browser lands on the callback with a forged state.
	forged := func(authURL string) error {
		u, err := url.Parse(authURL)
		if err != nil {
			return err
		}
		back, err := url.Parse(u.Query().Get("redirect_uri"))
		if err != nil {
			return err
		}
		back.RawQuery = url.Values{"code": {issuedCode}, "state": {"forged"}}.Encode()

		return browser(t)(back.String())
	}

	_, err := Login(t.Context(), AuthCodeConfig{
		AuthURL:  srv.URL + "/authorize",
		TokenURL: srv.URL + "/token",
		ClientID: "cli",
		Open:     forged,
	})
	require.EqualError(t, err, "authorization: state mismatch")
}

func TestLogin_ContextDone(t *testing.T) {
	srv := newAuthServer(t)

	ctx, cancel := context.WithCancel(t.Context())
	_, err := Login(ctx, AuthCodeConfig{
		AuthURL:  srv.URL + "/authorize",
		TokenURL: srv.URL + "/token",
		ClientID: "cli",
		Open:     func(string) error { cancel(); return nil }, // the user never signs in
	})
	require.ErrorIs(t, err, context.Canceled)
}
