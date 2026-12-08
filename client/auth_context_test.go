// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"

	"github.com/go-openapi/runtime"
)

type authCtxKey struct{}

// contextBearer returns a writer that reads its token from ctx, and records it in got.
func contextBearer(got *string) runtime.ClientAuthInfoWriter {
	return runtime.ClientAuthInfoWriterContextFunc(func(ctx context.Context, r runtime.ClientRequest, _ strfmt.Registry) error {
		token, _ := ctx.Value(authCtxKey{}).(string)
		*got = token

		return r.SetHeaderParam(runtime.HeaderAuthorization, "Bearer "+token)
	})
}

func newAuthServer(t *testing.T, check func(*http.Request) bool) *Runtime {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if !check(req) {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		rw.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)

	hu, err := url.Parse(server.URL)
	require.NoError(t, err)

	return New(hu.Host, "/", []string{schemeHTTP})
}

func statusReader() runtime.ClientResponseReader {
	return runtime.ClientResponseReaderFunc(func(response runtime.ClientResponse, _ runtime.Consumer) (any, error) {
		if response.Code() != http.StatusNoContent {
			return nil, runtime.NewAPIError("unexpected status", nil, response.Code())
		}
		return response.Code(), nil
	})
}

func TestRuntime_AuthContext(t *testing.T) {
	checkBearer := func(req *http.Request) bool {
		return req.Header.Get(runtime.HeaderAuthorization) == "Bearer from-context"
	}

	for _, tc := range []struct {
		name     string
		consumes string
		params   runtime.ClientRequestWriterFunc
	}{
		{
			name:     "no body",
			consumes: runtime.JSONMime,
			params:   func(_ runtime.ClientRequest, _ strfmt.Registry) error { return nil },
		},
		{
			name:     "buffered body",
			consumes: runtime.JSONMime,
			params: func(r runtime.ClientRequest, _ strfmt.Registry) error {
				return r.SetBodyParam(map[string]string{"a": "b"})
			},
		},
		{
			name:     "streaming body",
			consumes: runtime.MultipartFormMime,
			params: func(r runtime.ClientRequest, _ strfmt.Registry) error {
				return r.SetFileParam("file", runtime.NamedReader("file.txt", bytes.NewBufferString("content")))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newAuthServer(t, checkBearer)
			ctx := context.WithValue(t.Context(), authCtxKey{}, "from-context")

			t.Run("per-operation AuthInfo", func(t *testing.T) {
				var got string
				_, err := rt.SubmitContext(ctx, &runtime.ClientOperation{
					ID:                 operationID,
					Method:             http.MethodPost,
					PathPattern:        "/",
					ConsumesMediaTypes: []string{tc.consumes},
					Params:             tc.params,
					Reader:             statusReader(),
					AuthInfo:           contextBearer(&got),
				})
				require.NoError(t, err)
				assert.EqualT(t, "from-context", got)
			})

			t.Run("DefaultAuthentication", func(t *testing.T) {
				var got string
				rt.DefaultAuthentication = contextBearer(&got)
				t.Cleanup(func() { rt.DefaultAuthentication = nil })

				_, err := rt.SubmitContext(ctx, &runtime.ClientOperation{
					ID:                 operationID,
					Method:             http.MethodPost,
					PathPattern:        "/",
					ConsumesMediaTypes: []string{tc.consumes},
					Params:             tc.params,
					Reader:             statusReader(),
				})
				require.NoError(t, err)
				assert.EqualT(t, "from-context", got)
			})
		})
	}
}

func TestRuntime_AuthContextDeadline(t *testing.T) {
	rt := newAuthServer(t, func(*http.Request) bool { return true })

	var deadline time.Time
	var hasDeadline bool
	auth := runtime.ClientAuthInfoWriterContextFunc(func(ctx context.Context, _ runtime.ClientRequest, _ strfmt.Registry) error {
		deadline, hasDeadline = ctx.Deadline()
		return nil
	})

	start := time.Now()
	_, err := rt.SubmitContext(t.Context(), &runtime.ClientOperation{
		ID:          operationID,
		Method:      http.MethodGet,
		PathPattern: "/",
		Params: runtime.ClientRequestWriterFunc(func(r runtime.ClientRequest, _ strfmt.Registry) error {
			return r.SetTimeout(time.Minute)
		}),
		Reader:   statusReader(),
		AuthInfo: auth,
	})
	require.NoError(t, err)
	require.TrueT(t, hasDeadline)
	assert.WithinDuration(t, start.Add(time.Minute), deadline, 5*time.Second)
}

func TestRuntime_AuthContextError(t *testing.T) {
	var called bool
	rt := newAuthServer(t, func(*http.Request) bool {
		called = true
		return true
	})

	errNoToken := errors.New("no token")
	_, err := rt.SubmitContext(t.Context(), &runtime.ClientOperation{
		ID:          operationID,
		Method:      http.MethodGet,
		PathPattern: "/",
		Params:      runtime.ClientRequestWriterFunc(func(_ runtime.ClientRequest, _ strfmt.Registry) error { return nil }),
		Reader:      statusReader(),
		AuthInfo: runtime.ClientAuthInfoWriterContextFunc(func(_ context.Context, _ runtime.ClientRequest, _ strfmt.Registry) error {
			return errNoToken
		}),
	})
	require.ErrorIs(t, err, errNoToken)
	assert.FalseT(t, called)
}

func TestRuntime_APIKeyCookie(t *testing.T) {
	rt := newAuthServer(t, func(req *http.Request) bool {
		session, err := req.Cookie("session")
		if err != nil || session.Value != "the-session-id" {
			return false
		}
		theme, err := req.Cookie("theme")

		return err == nil && theme.Value == "dark"
	})

	_, err := rt.SubmitContext(t.Context(), &runtime.ClientOperation{
		ID:          operationID,
		Method:      http.MethodGet,
		PathPattern: "/",
		Params: runtime.ClientRequestWriterFunc(func(r runtime.ClientRequest, _ strfmt.Registry) error {
			return r.SetHeaderParam("Cookie", "theme=dark")
		}),
		Reader:   statusReader(),
		AuthInfo: APIKeyAuth("session", "cookie", "the-session-id"),
	})
	require.NoError(t, err)
}
