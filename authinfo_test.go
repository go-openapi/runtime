// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"context"
	"testing"

	"github.com/go-openapi/strfmt"
	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"
)

func TestAuthInfoWriter(t *testing.T) {
	const bearerToken = "Bearer the-token-goes-here"

	hand := ClientAuthInfoWriterFunc(func(r ClientRequest, _ strfmt.Registry) error {
		return r.SetHeaderParam(HeaderAuthorization, bearerToken)
	})

	tr := new(TestClientRequest)
	require.NoError(t, hand.AuthenticateRequest(tr, nil))
	assert.EqualT(t, bearerToken, tr.Headers.Get(HeaderAuthorization))
}

func TestAuthInfoWriterContext(t *testing.T) {
	type ctxKey struct{}

	var (
		called bool
		got    any
	)
	hand := ClientAuthInfoWriterContextFunc(func(ctx context.Context, r ClientRequest, _ strfmt.Registry) error {
		called = true
		got = ctx.Value(ctxKey{})
		return r.SetHeaderParam(HeaderAuthorization, "Bearer token")
	})

	t.Run("AuthenticateRequestContext passes ctx", func(t *testing.T) {
		ctx := context.WithValue(t.Context(), ctxKey{}, "value")
		tr := new(TestClientRequest)
		require.NoError(t, hand.AuthenticateRequestContext(ctx, tr, nil))
		assert.Equal(t, "value", got)
		assert.EqualT(t, "Bearer token", tr.Headers.Get(HeaderAuthorization))
	})

	t.Run("AuthenticateRequest uses a background context", func(t *testing.T) {
		called, got = false, nil
		tr := new(TestClientRequest)
		require.NoError(t, hand.AuthenticateRequest(tr, nil))
		require.TrueT(t, called)
		assert.Nil(t, got)
		assert.EqualT(t, "Bearer token", tr.Headers.Get(HeaderAuthorization))
	})

	t.Run("implements both interfaces", func(t *testing.T) {
		var w ClientAuthInfoWriter = hand
		_, ok := w.(ClientAuthInfoWriterContext)
		assert.TrueT(t, ok)
	})
}
