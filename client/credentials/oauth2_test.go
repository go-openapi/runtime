// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"
)

// tokenServer is a fake token endpoint. Its handler sees each request after
// the form is parsed, and the server keeps the requests for inspection.
type tokenServer struct {
	*httptest.Server

	mu       sync.Mutex
	requests []*http.Request
}

func newTokenServer(t *testing.T, handler func(http.ResponseWriter, *http.Request)) *tokenServer {
	t.Helper()

	ts := &tokenServer{}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if !assert.NoError(t, req.ParseForm()) {
			rw.WriteHeader(http.StatusBadRequest)
			return
		}
		ts.mu.Lock()
		ts.requests = append(ts.requests, req)
		ts.mu.Unlock()

		handler(rw, req)
	}))
	t.Cleanup(ts.Close)

	return ts
}

func (ts *tokenServer) Requests() []*http.Request {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	return append([]*http.Request(nil), ts.requests...)
}

const (
	fieldAccessToken  = "access_token"
	fieldRefreshToken = "refresh_token"
	fieldExpiresIn    = "expires_in"
	theToken          = "the-token"
	rotatedRefresh    = "refresh-2"
)

func writeJSON(rw http.ResponseWriter, status int, body map[string]any) {
	data, err := json.Marshal(body)
	if err != nil {
		rw.WriteHeader(http.StatusInternalServerError)
		return
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_, _ = rw.Write(data)
}

func TestClientCredentials(t *testing.T) {
	ts := newTokenServer(t, func(rw http.ResponseWriter, _ *http.Request) {
		writeJSON(rw, http.StatusOK, map[string]any{
			fieldAccessToken: theToken,
			"token_type":     "bearer",
			fieldExpiresIn:   3600,
		})
	})

	src := ClientCredentials(ClientCredentialsConfig{
		TokenURL:     ts.URL,
		ClientID:     "client id",
		ClientSecret: "se:cret",
		Scopes:       []string{"read", "write"},
		Params:       url.Values{"audience": {"https://api.example.com"}},
		AuthStyle:    AuthInHeader,
	})

	before := time.Now()
	token, expiry, err := src(t.Context())
	require.NoError(t, err)

	assert.EqualT(t, theToken, token.AccessToken)
	assert.EqualT(t, "bearer", token.TokenType)
	assert.WithinDuration(t, before.Add(time.Hour), expiry, 5*time.Second)
	assert.EqualT(t, expiry, token.Expiry)

	reqs := ts.Requests()
	require.Len(t, reqs, 1)
	req := reqs[0]
	assert.EqualT(t, http.MethodPost, req.Method)
	assert.EqualT(t, "application/json", req.Header.Get("Accept"))
	assert.EqualT(t, "client_credentials", req.PostForm.Get("grant_type"))
	assert.EqualT(t, "read write", req.PostForm.Get("scope"))
	assert.EqualT(t, "https://api.example.com", req.PostForm.Get("audience"))
	assert.Empty(t, req.PostForm.Get("client_secret"))

	// RFC 6749 §2.3.1: the id and secret are form-encoded before Basic encoding.
	user, password, ok := req.BasicAuth()
	require.TrueT(t, ok)
	assert.EqualT(t, "client+id", user)
	assert.EqualT(t, "se%3Acret", password)
}

func TestClientCredentials_AuthInParams(t *testing.T) {
	ts := newTokenServer(t, func(rw http.ResponseWriter, _ *http.Request) {
		writeJSON(rw, http.StatusOK, map[string]any{fieldAccessToken: theToken})
	})

	t.Run("with secret", func(t *testing.T) {
		_, _, err := ClientCredentials(ClientCredentialsConfig{
			TokenURL: ts.URL, ClientID: "id", ClientSecret: "secret", AuthStyle: AuthInParams,
		})(t.Context())
		require.NoError(t, err)

		req := ts.Requests()[0]
		_, _, hasBasic := req.BasicAuth()
		assert.FalseT(t, hasBasic)
		assert.EqualT(t, "id", req.PostForm.Get("client_id"))
		assert.EqualT(t, "secret", req.PostForm.Get("client_secret"))
	})

	t.Run("public client", func(t *testing.T) {
		_, _, err := ClientCredentials(ClientCredentialsConfig{
			TokenURL: ts.URL, ClientID: "id", AuthStyle: AuthInParams,
		})(t.Context())
		require.NoError(t, err)

		req := ts.Requests()[1]
		_, sent := req.PostForm["client_secret"]
		assert.FalseT(t, sent)
	})
}

func TestClientCredentials_AutoDetect(t *testing.T) {
	t.Run("falls back to params and keeps them", func(t *testing.T) {
		ts := newTokenServer(t, func(rw http.ResponseWriter, req *http.Request) {
			if _, _, ok := req.BasicAuth(); ok {
				writeJSON(rw, http.StatusUnauthorized, map[string]any{"error": "invalid_client"})
				return
			}
			writeJSON(rw, http.StatusOK, map[string]any{fieldAccessToken: theToken})
		})
		src := ClientCredentials(ClientCredentialsConfig{TokenURL: ts.URL, ClientID: "id", ClientSecret: "secret"})

		for range 2 {
			token, _, err := src(t.Context())
			require.NoError(t, err)
			assert.EqualT(t, theToken, token.AccessToken)
		}
		assert.Len(t, ts.Requests(), 3, "header, params, then params only")
	})

	t.Run("keeps the header when it works", func(t *testing.T) {
		ts := newTokenServer(t, func(rw http.ResponseWriter, _ *http.Request) {
			writeJSON(rw, http.StatusOK, map[string]any{fieldAccessToken: theToken})
		})
		src := ClientCredentials(ClientCredentialsConfig{TokenURL: ts.URL, ClientID: "id", ClientSecret: "secret"})

		for range 2 {
			_, _, err := src(t.Context())
			require.NoError(t, err)
		}
		reqs := ts.Requests()
		require.Len(t, reqs, 2)
		for _, req := range reqs {
			_, _, ok := req.BasicAuth()
			assert.TrueT(t, ok)
		}
	})

	t.Run("no retry on a server error", func(t *testing.T) {
		ts := newTokenServer(t, func(rw http.ResponseWriter, _ *http.Request) {
			rw.WriteHeader(http.StatusInternalServerError)
		})
		_, _, err := ClientCredentials(ClientCredentialsConfig{TokenURL: ts.URL, ClientID: "id"})(t.Context())

		var tokenErr *TokenError
		require.ErrorAs(t, err, &tokenErr)
		assert.EqualT(t, http.StatusInternalServerError, tokenErr.StatusCode)
		assert.Len(t, ts.Requests(), 1)
	})
}

func TestTokenEndpoint_Errors(t *testing.T) {
	t.Run("RFC 6749 error object", func(t *testing.T) {
		ts := newTokenServer(t, func(rw http.ResponseWriter, _ *http.Request) {
			writeJSON(rw, http.StatusBadRequest, map[string]any{
				"error":             "invalid_scope",
				"error_description": "scope admin is not allowed",
				"error_uri":         "https://example.com/errors",
			})
		})
		_, _, err := ClientCredentials(ClientCredentialsConfig{TokenURL: ts.URL, AuthStyle: AuthInHeader})(t.Context())

		var tokenErr *TokenError
		require.ErrorAs(t, err, &tokenErr)
		assert.Equal(t, TokenError{
			StatusCode:  http.StatusBadRequest,
			Code:        "invalid_scope",
			Description: "scope admin is not allowed",
			URI:         "https://example.com/errors",
		}, *tokenErr)
		assert.EqualT(t, "oauth2: token endpoint returned 400: invalid_scope: scope admin is not allowed", err.Error())
	})

	t.Run("non-JSON error body", func(t *testing.T) {
		ts := newTokenServer(t, func(rw http.ResponseWriter, _ *http.Request) {
			http.Error(rw, "bad gateway", http.StatusBadGateway)
		})
		_, _, err := ClientCredentials(ClientCredentialsConfig{TokenURL: ts.URL})(t.Context())

		var tokenErr *TokenError
		require.ErrorAs(t, err, &tokenErr)
		assert.Empty(t, tokenErr.Code)
		assert.EqualT(t, "oauth2: token endpoint returned 502", err.Error())
	})

	t.Run("does not leak the secret", func(t *testing.T) {
		ts := newTokenServer(t, func(rw http.ResponseWriter, _ *http.Request) {
			writeJSON(rw, http.StatusUnauthorized, map[string]any{"error": "invalid_client"})
		})
		_, _, err := ClientCredentials(ClientCredentialsConfig{
			TokenURL: ts.URL, ClientID: "id", ClientSecret: "very-secret",
		})(t.Context())
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "very-secret")
	})

	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{name: "missing access_token", body: `{"token_type":"bearer"}`, want: "no access_token"},
		{name: "invalid JSON", body: `{`, want: "parsing token response"},
		{name: "non-numeric expires_in", body: `{"access_token":"t","expires_in":"soon"}`, want: "parsing token response"},
		{name: "fractional expires_in", body: `{"access_token":"t","expires_in":1.5}`, want: "invalid expires_in"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := newTokenServer(t, func(rw http.ResponseWriter, _ *http.Request) {
				rw.Header().Set("Content-Type", "application/json")
				_, _ = rw.Write([]byte(tc.body))
			})
			_, _, err := ClientCredentials(ClientCredentialsConfig{TokenURL: ts.URL})(t.Context())
			require.Error(t, err)
			assert.StringContainsT(t, err.Error(), tc.want)
		})
	}

	t.Run("response too large", func(t *testing.T) {
		ts := newTokenServer(t, func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Set("Content-Type", "application/json")
			_, _ = rw.Write([]byte(`{"access_token":"` + strings.Repeat("a", maxTokenResponse) + `"}`))
		})
		_, _, err := ClientCredentials(ClientCredentialsConfig{TokenURL: ts.URL})(t.Context())
		require.Error(t, err)
		assert.StringContainsT(t, err.Error(), "exceeds")
	})

	t.Run("empty token URL", func(t *testing.T) {
		_, _, err := ClientCredentials(ClientCredentialsConfig{})(t.Context())
		require.Error(t, err)
		assert.StringContainsT(t, err.Error(), "empty token URL")
	})

	t.Run("unreachable endpoint", func(t *testing.T) {
		ts := newTokenServer(t, func(http.ResponseWriter, *http.Request) {})
		ts.Close()
		_, _, err := ClientCredentials(ClientCredentialsConfig{TokenURL: ts.URL})(t.Context())
		require.Error(t, err)
		var tokenErr *TokenError
		assert.FalseT(t, errors.As(err, &tokenErr))
	})
}

func TestParseToken(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	t.Run("form-encoded response", func(t *testing.T) {
		token, err := parseToken("application/x-www-form-urlencoded; charset=utf-8",
			[]byte("access_token=abc&token_type=bearer&refresh_token=r&expires_in=60"), now)
		require.NoError(t, err)
		assert.Equal(t, Token{AccessToken: "abc", TokenType: "bearer", RefreshToken: "r", Expiry: now.Add(time.Minute)}, token)
	})

	t.Run("expires_in as a string", func(t *testing.T) {
		token, err := parseToken("application/json", []byte(`{"access_token":"abc","expires_in":"60"}`), now)
		require.NoError(t, err)
		assert.EqualT(t, now.Add(time.Minute), token.Expiry)
	})

	t.Run("no expires_in", func(t *testing.T) {
		token, err := parseToken("application/json", []byte(`{"access_token":"abc"}`), now)
		require.NoError(t, err)
		assert.True(t, token.Expiry.IsZero())
	})
}

func TestRefreshToken(t *testing.T) {
	// The server rotates the refresh token on the first two calls, then returns none.
	var mu sync.Mutex
	call := 0
	ts := newTokenServer(t, func(rw http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		call++
		n := call
		mu.Unlock()

		body := map[string]any{fieldAccessToken: "access-" + strconv.Itoa(n), fieldExpiresIn: 60}
		switch n {
		case 1:
			body[fieldRefreshToken] = rotatedRefresh
		case 2:
			body[fieldRefreshToken] = rotatedRefresh // unchanged
		}
		writeJSON(rw, http.StatusOK, body)
	})

	var rotated []string
	src := RefreshToken(RefreshTokenConfig{
		TokenURL:     ts.URL,
		ClientID:     "id",
		ClientSecret: "secret",
		RefreshToken: "refresh-1",
		Scopes:       []string{"read"},
		OnRotate:     func(tok Token) { rotated = append(rotated, tok.RefreshToken) },
	})

	for i, want := range []struct{ access, refresh string }{
		{access: "access-1", refresh: rotatedRefresh},
		{access: "access-2", refresh: rotatedRefresh},
		{access: "access-3", refresh: rotatedRefresh},
	} {
		token, _, err := src(t.Context())
		require.NoError(t, err, "call %d", i+1)
		assert.EqualT(t, want.access, token.AccessToken)
		assert.EqualT(t, want.refresh, token.RefreshToken)
	}

	assert.Equal(t, []string{rotatedRefresh}, rotated, "OnRotate only runs on a change")

	reqs := ts.Requests()
	require.Len(t, reqs, 3)
	assert.EqualT(t, "refresh_token", reqs[0].PostForm.Get("grant_type"))
	assert.EqualT(t, "read", reqs[0].PostForm.Get("scope"))
	assert.EqualT(t, "refresh-1", reqs[0].PostForm.Get("refresh_token"))
	assert.EqualT(t, rotatedRefresh, reqs[1].PostForm.Get("refresh_token"))
	assert.EqualT(t, rotatedRefresh, reqs[2].PostForm.Get("refresh_token"))
}

func TestRefreshToken_InvalidGrant(t *testing.T) {
	ts := newTokenServer(t, func(rw http.ResponseWriter, _ *http.Request) {
		writeJSON(rw, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
	})

	_, _, err := RefreshToken(RefreshTokenConfig{TokenURL: ts.URL, RefreshToken: "dead", AuthStyle: AuthInHeader})(t.Context())

	var tokenErr *TokenError
	require.ErrorAs(t, err, &tokenErr)
	assert.EqualT(t, "invalid_grant", tokenErr.Code)
}
