// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

// Package credentials provides client auth writers whose credentials are
// fetched at request time, cached, and refreshed before they expire.
//
// A [Source] fetches a credential and its expiry. A [Cache] wraps a source:
// it returns the cached value until shortly before the expiry, and runs one
// fetch at a time for all goroutines. The writers [Bearer], [APIKey], [Basic],
// [OAuth2] and [Cookies] read a cache on each request and set the request
// headers.
//
// [ClientCredentials] and [RefreshToken] are ready-made sources for the
// OAuth2 client credentials and refresh token grants (RFC 6749).
// [SessionCookies] logs in and keeps the session cookies of the response, and
// [SessionCookie] keeps the value of one cookie.
// They only use the standard library. [Static] wraps a credential that does
// not change.
//
// Use a writer as [client.Runtime.DefaultAuthentication], or pass it as the
// authInfo argument of a generated client method:
//
//	tokens := credentials.New(credentials.ClientCredentials(credentials.ClientCredentialsConfig{
//		TokenURL:     "https://auth.example.com/oauth2/token",
//		ClientID:     clientID,
//		ClientSecret: clientSecret,
//	}))
//	rt.DefaultAuthentication = credentials.OAuth2(tokens)
//
// The writers fetch with the request context, so the fetch counts against
// the request timeout.
package credentials
