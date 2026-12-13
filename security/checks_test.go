// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package security

import (
	"context"
	stderrors "errors"
	"net/http"
	"testing"

	"github.com/go-openapi/errors"
	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"

	"github.com/go-openapi/runtime/internal/challenge"
)

type testUser struct{ name string }

func requireStatus(t *testing.T, status int, err error) {
	t.Helper()

	require.Error(t, err)
	assert.EqualT(t, status, challenge.Status(err))
}

func TestCheckUserPass(t *testing.T) {
	errDown := stderrors.New("database down")
	check := CheckUserPass(func(ctx context.Context, user, password string) (*testUser, error) {
		if ctx == nil || password != testPassword {
			return nil, errDown
		}

		return &testUser{name: user}, nil
	})

	ctx, user, err := check(t.Context(), principal, testPassword)
	require.NoError(t, err)
	assert.Equal(t, t.Context(), ctx)
	assert.Equal(t, &testUser{name: principal}, user)

	ctx, user, err = check(t.Context(), principal, "wrong")
	require.ErrorIs(t, err, errDown)
	assert.Equal(t, t.Context(), ctx)
	assert.Nil(t, user)
}

func TestCheckToken(t *testing.T) {
	check := CheckToken(StaticKeys(map[string]*testUser{validToken: {name: principal}}))

	ctx, user, err := check(t.Context(), validToken)
	require.NoError(t, err)
	assert.Equal(t, t.Context(), ctx)
	assert.Equal(t, &testUser{name: principal}, user)

	ctx, user, err = check(t.Context(), invalidToken)
	requireStatus(t, http.StatusUnauthorized, err)
	assert.Equal(t, t.Context(), ctx)
	assert.Nil(t, user)
}

func TestCheckScopedToken(t *testing.T) {
	user := &testUser{name: principal}

	for _, tc := range []struct {
		name     string
		user     *testUser
		granted  []string
		err      error
		required []string
		accepted bool
		status   int
		message  string
	}{
		{name: "no scope required", user: user, accepted: true},
		{name: "scopes granted", user: user, granted: []string{"admin", "read", "other"}, required: []string{"read", "admin"}, accepted: true},
		{
			name: "scopes missing", user: user, granted: []string{"read"}, required: []string{"admin", "read", "write"},
			status: http.StatusForbidden, message: "missing scope: admin write",
		},
		{name: "rejected token", user: user, granted: []string{"read"}, err: errors.Unauthenticated("token"), required: []string{"read"}, status: http.StatusUnauthorized},
		{name: "no principal", required: []string{"read"}}, // the runtime answers 401, not 403
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := CheckScopedToken(func(context.Context, string) (*testUser, []string, error) {
				return tc.user, tc.granted, tc.err
			})

			ctx, got, err := check(t.Context(), validToken, tc.required)
			assert.Equal(t, t.Context(), ctx)

			if tc.accepted {
				require.NoError(t, err)
				assert.Equal(t, user, got)

				return
			}

			assert.Nil(t, got)
			if tc.status == 0 {
				require.NoError(t, err)

				return
			}
			requireStatus(t, tc.status, err)
			if tc.message != "" {
				assert.EqualError(t, err, tc.message)
			}
		})
	}
}

func TestCheckNil(t *testing.T) {
	assert.Nil(t, CheckUserPass[any](nil))
	assert.Nil(t, CheckToken[any](nil))
	assert.Nil(t, CheckScopedToken[any](nil))
}

// TestChecksWithAuthenticators passes the checks to the authenticators, which expect a principal of type any.
func TestChecksWithAuthenticators(t *testing.T) {
	key := APIKeyAuthCtx("key", "query", CheckToken(StaticKeys(map[string]any{validToken: principal})))
	bearer := BearerAuthCtx(owners, CheckScopedToken(func(context.Context, string) (any, []string, error) {
		return principal, nil, nil
	}))

	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "/?key="+validToken+"&access_token="+validToken, nil)
	require.NoError(t, err)

	applies, user, err := key.Authenticate(r)
	require.NoError(t, err)
	assert.TrueT(t, applies)
	assert.Equal(t, principal, user)

	applies, _, err = bearer.Authenticate(&ScopedAuthRequest{Request: r, RequiredScopes: []string{"admin"}})
	requireStatus(t, http.StatusForbidden, err)
	assert.TrueT(t, applies)
	assert.Equal(t, `Bearer realm="API", error="insufficient_scope", scope="admin"`, challenge.From(r.Context())[0].String())
}

func TestStaticKeys(t *testing.T) {
	check := StaticKeys(map[string]string{"first": "a", "second": "b"})

	for key, want := range map[string]string{"first": "a", "second": "b"} {
		got, err := check(t.Context(), key)
		require.NoError(t, err)
		assert.EqualT(t, want, got)
	}

	for _, key := range []string{"", "firs", "first ", "third"} {
		got, err := check(t.Context(), key)
		requireStatus(t, http.StatusUnauthorized, err)
		assert.Empty(t, got)
	}

	t.Run("with an empty key in the set", func(t *testing.T) {
		check := StaticKeys(map[string]string{"first": "a", "": "b"})
		for _, key := range []string{"", "first", "third"} {
			got, err := check(t.Context(), key)
			require.ErrorIs(t, err, errEmptyKey)
			assert.Empty(t, got)
		}
	})
}
