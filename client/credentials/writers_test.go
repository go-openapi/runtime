// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/runtime/client/internal/request"
)

func static[T any](value T) *Cache[T] {
	return New(Source[T](func(_ context.Context) (T, time.Time, error) {
		return value, time.Time{}, nil
	}))
}

func authenticate(t *testing.T, w runtime.ClientAuthInfoWriter) *request.Request {
	t.Helper()

	r := request.New(http.MethodGet, "/", nil)
	require.NoError(t, request.Authenticate(t.Context(), w, r, nil))

	return r
}

func TestBearer(t *testing.T) {
	r := authenticate(t, Bearer(static("the-token")))
	assert.EqualT(t, "Bearer the-token", r.GetHeaderParams().Get(runtime.HeaderAuthorization))
}

func TestAPIKey(t *testing.T) {
	t.Run("header", func(t *testing.T) {
		r := authenticate(t, APIKey("X-Api-Key", "header", static("the-key")))
		assert.EqualT(t, "the-key", r.GetHeaderParams().Get("X-Api-Key"))
	})

	t.Run("query", func(t *testing.T) {
		r := authenticate(t, APIKey("api_key", "query", static("the-key")))
		assert.EqualT(t, "the-key", r.GetQueryParams().Get("api_key"))
	})

	t.Run("cookie", func(t *testing.T) {
		r := authenticate(t, APIKey("session", "cookie", static("the-key")))
		assert.EqualT(t, "session=the-key", r.GetHeaderParams().Get("Cookie"))
	})
}

func TestBasic(t *testing.T) {
	r := authenticate(t, Basic(static(UserPassword{Username: "alice", Password: "s3cret"})))

	req := &http.Request{Header: r.GetHeaderParams()}
	user, password, ok := req.BasicAuth()
	require.TrueT(t, ok)
	assert.EqualT(t, "alice", user)
	assert.EqualT(t, "s3cret", password)
}

func TestOAuth2(t *testing.T) {
	const bearerABC = "Bearer abc"

	for _, tc := range []struct {
		tokenType string
		want      string
	}{
		{tokenType: "", want: bearerABC},
		{tokenType: "bearer", want: bearerABC},
		{tokenType: "BEARER", want: bearerABC},
		{tokenType: "MAC", want: "MAC abc"},
	} {
		t.Run(tc.tokenType, func(t *testing.T) {
			r := authenticate(t, OAuth2(static(Token{AccessToken: "abc", TokenType: tc.tokenType})))
			assert.EqualT(t, tc.want, r.GetHeaderParams().Get(runtime.HeaderAuthorization))
		})
	}
}

func TestWriter_SourceError(t *testing.T) {
	errDown := errors.New("down")
	c := New(Source[string](func(_ context.Context) (string, time.Time, error) {
		return "", time.Time{}, errDown
	}))

	r := request.New(http.MethodGet, "/", nil)
	err := request.Authenticate(t.Context(), Bearer(c), r, nil)
	require.ErrorIs(t, err, errDown)
	assert.Empty(t, r.GetHeaderParams().Get(runtime.HeaderAuthorization))
}

func TestWriter_UsesRequestContext(t *testing.T) {
	type key struct{}
	var got any
	c := New(Source[string](func(ctx context.Context) (string, time.Time, error) {
		got = ctx.Value(key{})
		return "token", time.Time{}, nil
	}))

	ctx := context.WithValue(t.Context(), key{}, "value")
	require.NoError(t, request.Authenticate(ctx, Bearer(c), request.New(http.MethodGet, "/", nil), nil))
	assert.Equal(t, "value", got)
}
