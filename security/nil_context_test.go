// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package security

import (
	"context"
	"net/http"
	"testing"

	"github.com/go-openapi/errors"
	"github.com/go-openapi/runtime"
	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"
)

// TestNilContext checks that a credential check that returns a nil context keeps the context of the request.
func TestNilContext(t *testing.T) {
	const keyHeader = "X-Api-Key"

	check := func(credential string) (context.Context, any, error) {
		if credential != validToken {
			return nil, nil, errors.Unauthenticated("test")
		}

		return nil, principal, nil
	}

	for _, tc := range []struct {
		name          string
		authenticator runtime.Authenticator
		setCredential func(*http.Request, string)
		verify        func(t *testing.T, r *http.Request, failed bool)
	}{
		{
			name: "basic",
			authenticator: BasicAuthCtx(func(_ context.Context, _, password string) (context.Context, any, error) {
				return check(password)
			}),
			setCredential: func(r *http.Request, credential string) { r.SetBasicAuth(principal, credential) },
			verify: func(t *testing.T, r *http.Request, failed bool) {
				t.Helper()
				if failed {
					assert.EqualT(t, DefaultRealmName, FailedBasicAuth(r))
				} else {
					assert.Empty(t, FailedBasicAuth(r))
				}
			},
		},
		{
			name: "api key",
			authenticator: APIKeyAuthCtx(keyHeader, "header", func(_ context.Context, token string) (context.Context, any, error) {
				return check(token)
			}),
			setCredential: func(r *http.Request, credential string) { r.Header.Set(keyHeader, credential) },
		},
		{
			name: "bearer",
			authenticator: BearerAuthCtx(owners, func(_ context.Context, token string, _ []string) (context.Context, any, error) {
				return check(token)
			}),
			setCredential: func(r *http.Request, credential string) {
				r.Header.Set(runtime.HeaderAuthorization, "Bearer "+credential)
			},
			verify: func(t *testing.T, r *http.Request, _ bool) {
				t.Helper()
				assert.EqualT(t, owners, OAuth2SchemeName(r))
			},
		},
	} {
		for credential, failed := range map[string]bool{validToken: false, invalidToken: true} {
			t.Run(tc.name+" with "+credential, func(t *testing.T) {
				ctx := context.WithValue(t.Context(), original, wisdom)
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, authPath, nil)
				require.NoError(t, err)
				tc.setCredential(req, credential)

				var (
					applies bool
					usr     any
				)
				require.NotPanics(t, func() {
					applies, usr, err = tc.authenticator.Authenticate(&ScopedAuthRequest{Request: req})
				})

				assert.TrueT(t, applies)
				if failed {
					require.Error(t, err)
					assert.Nil(t, usr)
				} else {
					require.NoError(t, err)
					assert.Equal(t, principal, usr)
				}
				assert.Equal(t, wisdom, req.Context().Value(original))
				if tc.verify != nil {
					tc.verify(t, req, failed)
				}
			})
		}
	}
}
