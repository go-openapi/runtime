// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package middleware

import (
	stdcontext "context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-openapi/errors"
	"github.com/go-openapi/loads"
	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/runtime/middleware/untyped"
	"github.com/go-openapi/runtime/security"
)

const challengeSpec = `{
  "swagger": "2.0",
  "info": {"title": "challenges", "version": "1.0"},
  "consumes": ["application/json"],
  "produces": ["application/json"],
  "securityDefinitions": {
    "basic": {"type": "basic"},
    "key": {"type": "apiKey", "in": "header", "name": "X-API-Key"},
    "bearer": {
      "type": "oauth2", "flow": "accessCode",
      "authorizationUrl": "https://example.com/auth", "tokenUrl": "https://example.com/token",
      "scopes": {"read": "read", "admin": "admin"}
    }
  },
  "paths": {
    "/basic": {"get": {"operationId": "basic", "security": [{"basic": []}], "responses": {"200": {"description": "OK"}}}},
    "/key": {"get": {"operationId": "key", "security": [{"key": []}], "responses": {"200": {"description": "OK"}}}},
    "/bearer": {"get": {"operationId": "bearer", "security": [{"bearer": ["read", "admin"]}], "responses": {"200": {"description": "OK"}}}},
    "/or": {"get": {
      "operationId": "or", "security": [{"basic": []}, {"bearer": ["read"]}],
      "parameters": [{"name": "limit", "in": "query", "type": "integer"}],
      "responses": {"200": {"description": "OK"}}
    }},
    "/and": {"get": {"operationId": "and", "security": [{"bearer": ["read"], "key": []}], "responses": {"200": {"description": "OK"}}}},
    "/or-key": {"get": {"operationId": "orKey", "security": [{"bearer": ["read"]}, {"key": []}], "responses": {"200": {"description": "OK"}}}},
    "/twice": {"get": {"operationId": "twice", "security": [{"bearer": ["admin"]}, {"bearer": ["read"], "key": []}], "responses": {"200": {"description": "OK"}}}},
    "/optional": {"get": {
      "operationId": "optional", "security": [{"bearer": ["read"]}, {}],
      "parameters": [{"name": "limit", "in": "query", "type": "integer"}],
      "responses": {"200": {"description": "OK"}}
    }}
  }
}`

const (
	credGood      = "good"
	credBad       = "bad"
	credForbidden = "forbidden"
	credNobody    = "nobody"
	credDown      = "down"
	credPlain     = "plain"

	basicHeader   = `Basic realm="API"`
	oauth2Header  = `Bearer realm="API"`
	invalidHeader = `Bearer realm="API", error="invalid_token"`
)

// checkCredential accepts "good", and returns the error or the empty principal that the other values ask for.
func checkCredential(credential string) (any, error) {
	switch credential {
	case credGood:
		return "user", nil
	case credForbidden:
		return nil, errors.New(http.StatusForbidden, "access denied")
	case credDown:
		return nil, errors.New(http.StatusServiceUnavailable, "try later")
	case credPlain:
		return nil, stderrors.New("no status code")
	case credNobody:
		return nil, nil //nolint:nilnil // a user function may return no principal without an error
	default:
		return nil, errors.Unauthenticated("test")
	}
}

func challengeHandler(t *testing.T, withContext bool, customize func(*untyped.API)) http.Handler {
	t.Helper()

	doc, err := loads.Analyzed([]byte(challengeSpec), "")
	require.NoError(t, err)

	api := untyped.NewAPI(doc).WithJSONDefaults()
	if withContext {
		// the functions return a context of their own, not derived from the context of the request
		own := stdcontext.Background()
		api.RegisterAuth("basic", security.BasicAuthCtx(func(_ stdcontext.Context, _, password string) (stdcontext.Context, any, error) {
			p, err := checkCredential(password)
			return own, p, err
		}))
		api.RegisterAuth("key", security.APIKeyAuthCtx("X-API-Key", "header", func(_ stdcontext.Context, token string) (stdcontext.Context, any, error) {
			p, err := checkCredential(token)
			return own, p, err
		}))
		api.RegisterAuth("bearer", security.BearerAuthCtx("bearer", func(_ stdcontext.Context, token string, _ []string) (stdcontext.Context, any, error) {
			p, err := checkCredential(token)
			return own, p, err
		}))
	} else {
		api.RegisterAuth("basic", security.BasicAuth(func(_, password string) (any, error) { return checkCredential(password) }))
		api.RegisterAuth("key", security.APIKeyAuth("X-API-Key", "header", checkCredential))
		api.RegisterAuth("bearer", security.BearerAuth("bearer", func(token string, _ []string) (any, error) { return checkCredential(token) }))
	}

	for _, path := range []string{"basic", "key", "bearer", "or", "or-key", "and", "twice", "optional"} {
		api.RegisterOperation(http.MethodGet, "/"+path, runtime.OperationHandlerFunc(func(any) (any, error) {
			return map[string]string{}, nil
		}))
	}
	if customize != nil {
		customize(api)
	}

	return Serve(doc, api)
}

func callChallenge(t *testing.T, handler http.Handler, target, user, bearer, key string) *httptest.ResponseRecorder {
	t.Helper()

	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	if user != "" {
		r.SetBasicAuth("user", user)
	}
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	if key != "" {
		r.Header.Set("X-Api-Key", key)
	}

	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)

	return w
}

func TestAuthenticateChallenges(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name               string
		target             string
		basic, bearer, key string
		status             int
		challenges         []string
	}{
		{name: "basic without credential", target: "/basic", status: 401, challenges: []string{basicHeader}},
		{name: "basic rejected", target: "/basic", basic: credBad, status: 401, challenges: []string{basicHeader}},
		{name: "basic forbidden", target: "/basic", basic: credForbidden, status: 403, challenges: []string{basicHeader}},
		{name: "basic without principal", target: "/basic", basic: credNobody, status: 401, challenges: []string{basicHeader}},
		{name: "basic unavailable", target: "/basic", basic: credDown, status: 503},
		{name: "basic accepted", target: "/basic", basic: credGood, status: 200},

		{name: "key without credential", target: "/key", status: 401},
		{name: "key rejected", target: "/key", key: credBad, status: 401},

		{name: "bearer without token", target: "/bearer", status: 401, challenges: []string{oauth2Header}},
		{name: "bearer rejected", target: "/bearer", bearer: credBad, status: 401, challenges: []string{invalidHeader}},
		{name: "bearer without principal", target: "/bearer", bearer: credNobody, status: 401, challenges: []string{invalidHeader}},
		{
			name: "bearer without scope", target: "/bearer", bearer: credForbidden, status: 403,
			challenges: []string{`Bearer realm="API", error="insufficient_scope", scope="read admin"`},
		},
		{name: "bearer unavailable", target: "/bearer", bearer: credDown, status: 503},
		{name: "bearer accepted", target: "/bearer", bearer: credGood, status: 200},

		{name: "or without credential", target: "/or", status: 401, challenges: []string{basicHeader, oauth2Header}},
		{name: "or with bearer rejected", target: "/or", bearer: credBad, status: 401, challenges: []string{basicHeader, invalidHeader}},
		{name: "or with basic rejected", target: "/or", basic: credBad, status: 401, challenges: []string{basicHeader, oauth2Header}},
		{name: "or with bearer accepted", target: "/or", bearer: credGood, status: 200},
		{name: "or with bearer accepted and invalid parameter", target: "/or?limit=x", bearer: credGood, status: 422},
		{name: "or with basic accepted and invalid parameter", target: "/or?limit=x", basic: credGood, status: 422},

		{name: "and without key", target: "/and", bearer: credGood, status: 401},
		{name: "and without token", target: "/and", key: credGood, status: 401, challenges: []string{oauth2Header}},
		{name: "and accepted", target: "/and", bearer: credGood, key: credGood, status: 200},

		{name: "or with key rejected", target: "/or-key", key: credBad, status: 401, challenges: []string{oauth2Header}},
		{name: "or with key accepted", target: "/or-key", key: credGood, status: 200},

		{name: "one challenge for two bearer requirements", target: "/twice", status: 401, challenges: []string{oauth2Header}},

		{name: "optional without token", target: "/optional", status: 200},
		{name: "optional without token and invalid parameter", target: "/optional?limit=x", status: 422},
		{name: "optional with bearer rejected", target: "/optional", bearer: credBad, status: 401, challenges: []string{invalidHeader}},
	} {
		for _, withContext := range []bool{false, true} {
			name := tc.name
			if withContext {
				name += ", with context"
			}

			t.Run(name, func(t *testing.T) {
				t.Parallel()

				w := callChallenge(t, challengeHandler(t, withContext, nil), tc.target, tc.basic, tc.bearer, tc.key)

				assert.EqualT(t, tc.status, w.Code)
				assert.ElementsMatch(t, tc.challenges, w.Header().Values("WWW-Authenticate"))
			})
		}
	}
}

func TestChallengesAndAuthorizer(t *testing.T) {
	t.Parallel()

	var realm string
	handler := challengeHandler(t, false, func(api *untyped.API) {
		api.RegisterAuthorizer(runtime.AuthorizerFunc(func(r *http.Request, _ any) error {
			realm = security.FailedBasicAuth(r)
			return errors.New(http.StatusForbidden, "not yours")
		}))
	})

	w := callChallenge(t, handler, "/or", "", credGood, "")

	assert.EqualT(t, http.StatusForbidden, w.Code)
	assert.Empty(t, w.Header().Values("WWW-Authenticate"))
	assert.Empty(t, realm, "bearer accepted the request: basic authentication did not fail")
}

func TestChallengesAndServeError(t *testing.T) {
	t.Parallel()

	t.Run("a custom ServeError that maps a plain error gets the challenge", func(t *testing.T) {
		t.Parallel()

		handler := challengeHandler(t, false, func(api *untyped.API) {
			api.ServeError = func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusUnauthorized) }
		})
		w := callChallenge(t, handler, "/bearer", "", credPlain, "")

		assert.EqualT(t, http.StatusUnauthorized, w.Code)
		assert.Equal(t, []string{`Bearer realm="API"`}, w.Header().Values("WWW-Authenticate"))
	})

	t.Run("a header set by an outer middleware stays", func(t *testing.T) {
		t.Parallel()

		const custom = `Bearer realm="mine"`
		next := challengeHandler(t, false, nil)
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("WWW-Authenticate", custom)
			next.ServeHTTP(w, r)
		})
		w := callChallenge(t, handler, "/bearer", "", "", "")

		assert.EqualT(t, http.StatusUnauthorized, w.Code)
		assert.Equal(t, []string{custom}, w.Header().Values("WWW-Authenticate"))
	})
}
