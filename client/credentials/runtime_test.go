// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/go-openapi/strfmt"
	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/runtime/client"
)

func TestRuntime_ClientCredentials(t *testing.T) {
	tokenServer := newTokenServer(t, func(rw http.ResponseWriter, _ *http.Request) {
		writeJSON(rw, http.StatusOK, map[string]any{fieldAccessToken: theToken, fieldExpiresIn: 3600})
	})

	var apiCalls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		apiCalls.Add(1)
		if req.Header.Get(runtime.HeaderAuthorization) != "Bearer "+theToken {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		rw.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(api.Close)

	hu, err := url.Parse(api.URL)
	require.NoError(t, err)

	rt := client.New(hu.Host, "/", []string{"http"})
	rt.DefaultAuthentication = OAuth2(New(ClientCredentials(ClientCredentialsConfig{
		TokenURL:     tokenServer.URL,
		ClientID:     "id",
		ClientSecret: "secret",
	})))

	for range 3 {
		_, err := rt.SubmitContext(t.Context(), &runtime.ClientOperation{
			ID:          "getThing",
			Method:      http.MethodGet,
			PathPattern: "/thing",
			Params:      runtime.ClientRequestWriterFunc(func(runtime.ClientRequest, strfmt.Registry) error { return nil }),
			Reader: runtime.ClientResponseReaderFunc(func(resp runtime.ClientResponse, _ runtime.Consumer) (any, error) {
				if resp.Code() != http.StatusNoContent {
					return nil, runtime.NewAPIError("unexpected status", nil, resp.Code())
				}
				return resp.Code(), nil
			}),
		})
		require.NoError(t, err)
	}

	assert.EqualT(t, int32(3), apiCalls.Load())
	assert.Len(t, tokenServer.Requests(), 1, "the cache reuses the token")
}
