// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"context"
	"strings"

	"github.com/go-openapi/strfmt"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/runtime/client"
)

// UserPassword is a credential for HTTP Basic authentication.
type UserPassword struct {
	Username string
	Password string
}

// Bearer returns a writer that sets "Authorization: Bearer <token>", with the
// token read from c on each request.
func Bearer(c *Cache[string]) runtime.ClientAuthInfoWriter {
	return fromCache(c, client.BearerToken)
}

// APIKey returns a writer that sets an API key read from c on each request.
//
// name and in have the same meaning as for [client.APIKeyAuth].
func APIKey(name, in string, c *Cache[string]) runtime.ClientAuthInfoWriter {
	return fromCache(c, func(key string) runtime.ClientAuthInfoWriter {
		return client.APIKeyAuth(name, in, key)
	})
}

// Basic returns a writer that sets HTTP Basic authentication, with the user
// and password read from c on each request.
func Basic(c *Cache[UserPassword]) runtime.ClientAuthInfoWriter {
	return fromCache(c, func(up UserPassword) runtime.ClientAuthInfoWriter {
		return client.BasicAuth(up.Username, up.Password)
	})
}

// OAuth2 returns a writer that sets "Authorization: <type> <access token>",
// with the token read from c on each request.
//
// The type is [Token.TokenType], or "Bearer" when it is empty. A type of
// "bearer" in any case is sent as "Bearer": some servers return it in lower
// case but only accept the RFC 6750 spelling.
func OAuth2(c *Cache[Token]) runtime.ClientAuthInfoWriter {
	return fromCache(c, func(t Token) runtime.ClientAuthInfoWriter {
		return runtime.ClientAuthInfoWriterFunc(func(r runtime.ClientRequest, _ strfmt.Registry) error {
			return r.SetHeaderParam(runtime.HeaderAuthorization, t.authorizationType()+" "+t.AccessToken)
		})
	})
}

func (t Token) authorizationType() string {
	if t.TokenType == "" || strings.EqualFold(t.TokenType, "bearer") {
		return "Bearer"
	}

	return t.TokenType
}

// fromCache returns a writer that reads c with the request context and
// hands the value to the writer built by write.
func fromCache[T any](c *Cache[T], write func(T) runtime.ClientAuthInfoWriter) runtime.ClientAuthInfoWriter {
	return runtime.ClientAuthInfoWriterContextFunc(func(ctx context.Context, r runtime.ClientRequest, reg strfmt.Registry) error {
		value, err := c.Get(ctx)
		if err != nil {
			return err
		}

		return write(value).AuthenticateRequest(r, reg)
	})
}
