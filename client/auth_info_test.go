// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/go-openapi/strfmt"

	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/runtime/client/internal/request"
)

func TestBasicAuth(t *testing.T) {
	r := request.New(http.MethodGet, "/", nil)
	writer := BasicAuth("someone", "with a password")
	err := writer.AuthenticateRequest(r, nil)
	require.NoError(t, err)

	req := new(http.Request)
	req.Header = make(http.Header)
	req.Header.Set(runtime.HeaderAuthorization, r.GetHeaderParams().Get(runtime.HeaderAuthorization))
	usr, pw, ok := req.BasicAuth()
	require.TrueT(t, ok)
	assert.EqualT(t, "someone", usr)
	assert.EqualT(t, "with a password", pw)
}

func TestAPIKeyAuth_Query(t *testing.T) {
	r := request.New(http.MethodGet, "/", nil)
	writer := APIKeyAuth("api_key", "query", "the-shared-key")
	err := writer.AuthenticateRequest(r, nil)
	require.NoError(t, err)

	assert.EqualT(t, "the-shared-key", r.GetQueryParams().Get("api_key"))
}

func TestAPIKeyAuth_Header(t *testing.T) {
	r := request.New(http.MethodGet, "/", nil)

	writer := APIKeyAuth("X-Api-Token", "header", "the-shared-key")
	err := writer.AuthenticateRequest(r, nil)
	require.NoError(t, err)

	assert.EqualT(t, "the-shared-key", r.GetHeaderParams().Get("X-Api-Token"))
}

func TestBearerTokenAuth(t *testing.T) {
	r := request.New(http.MethodGet, "/", nil)

	writer := BearerToken("the-shared-token")
	err := writer.AuthenticateRequest(r, nil)
	require.NoError(t, err)

	assert.EqualT(t, "Bearer the-shared-token", r.GetHeaderParams().Get(runtime.HeaderAuthorization))
}

func TestCompose(t *testing.T) {
	r := request.New(http.MethodGet, "/", nil)

	writer := Compose(APIKeyAuth("X-Api-Key", "header", "the-api-key"), APIKeyAuth("X-Secret-Key", "header", "the-secret-key"))
	err := writer.AuthenticateRequest(r, nil)
	require.NoError(t, err)

	assert.EqualT(t, "the-api-key", r.GetHeaderParams().Get("X-Api-Key"))
	assert.EqualT(t, "the-secret-key", r.GetHeaderParams().Get("X-Secret-Key"))
}

func TestAPIKeyAuth_Cookie(t *testing.T) {
	t.Run("sets the cookie", func(t *testing.T) {
		r := request.New(http.MethodGet, "/", nil)
		require.NoError(t, APIKeyAuth("session", "cookie", "the-session-id").AuthenticateRequest(r, nil))

		assert.EqualT(t, "session=the-session-id", r.GetHeaderParams().Get("Cookie"))
	})

	t.Run("keeps the cookies already set", func(t *testing.T) {
		r := request.New(http.MethodGet, "/", nil)
		require.NoError(t, r.SetHeaderParam("Cookie", "theme=dark"))
		require.NoError(t, APIKeyAuth("session", "cookie", "the-session-id").AuthenticateRequest(r, nil))

		assert.EqualT(t, "theme=dark; session=the-session-id", r.GetHeaderParams().Get("Cookie"))
	})

	t.Run("in is case-insensitive", func(t *testing.T) {
		r := request.New(http.MethodGet, "/", nil)
		require.NoError(t, APIKeyAuth("session", "Cookie", "the-session-id").AuthenticateRequest(r, nil))

		assert.EqualT(t, "session=the-session-id", r.GetHeaderParams().Get("Cookie"))
	})

	t.Run("rejects an invalid cookie name", func(t *testing.T) {
		r := request.New(http.MethodGet, "/", nil)
		err := APIKeyAuth("bad name", "cookie", "v").AuthenticateRequest(r, nil)

		require.Error(t, err)
		assert.Empty(t, r.GetHeaderParams().Get("Cookie"))
	})

	t.Run("rejects an invalid cookie value", func(t *testing.T) {
		r := request.New(http.MethodGet, "/", nil)
		err := APIKeyAuth("session", "cookie", "a;b").AuthenticateRequest(r, nil)

		require.Error(t, err)
		assert.Empty(t, r.GetHeaderParams().Get("Cookie"))
	})
}

func TestAPIKeyAuth_UnknownIn(t *testing.T) {
	writer := APIKeyAuth("key", "body", "v")
	require.NotNil(t, writer)

	err := writer.AuthenticateRequest(request.New(http.MethodGet, "/", nil), nil)
	require.Error(t, err)
	assert.StringContainsT(t, err.Error(), `"body"`)
}

func TestCompose_ForwardsContextAndRegistry(t *testing.T) {
	type ctxKey struct{}
	registry := strfmt.NewFormats()

	var (
		gotValue    any
		gotRegistry strfmt.Registry
		plainCalled bool
	)
	withContext := runtime.ClientAuthInfoWriterContextFunc(func(ctx context.Context, _ runtime.ClientRequest, reg strfmt.Registry) error {
		gotValue = ctx.Value(ctxKey{})
		gotRegistry = reg
		return nil
	})
	plain := runtime.ClientAuthInfoWriterFunc(func(_ runtime.ClientRequest, reg strfmt.Registry) error {
		plainCalled = true
		assert.Equal(t, registry, reg)
		return nil
	})

	writer, ok := Compose(plain, nil, withContext).(runtime.ClientAuthInfoWriterContext)
	require.TrueT(t, ok)

	ctx := context.WithValue(t.Context(), ctxKey{}, "value")
	require.NoError(t, writer.AuthenticateRequestContext(ctx, request.New(http.MethodGet, "/", nil), registry))

	assert.TrueT(t, plainCalled)
	assert.Equal(t, "value", gotValue)
	assert.Equal(t, registry, gotRegistry)
}

func TestCompose_StopsOnError(t *testing.T) {
	errAuth := errors.New("auth failed")
	var secondCalled bool

	writer := Compose(
		runtime.ClientAuthInfoWriterFunc(func(_ runtime.ClientRequest, _ strfmt.Registry) error { return errAuth }),
		runtime.ClientAuthInfoWriterFunc(func(_ runtime.ClientRequest, _ strfmt.Registry) error {
			secondCalled = true
			return nil
		}),
	)

	err := writer.AuthenticateRequest(request.New(http.MethodGet, "/", nil), nil)
	require.ErrorIs(t, err, errAuth)
	assert.FalseT(t, secondCalled)
}
