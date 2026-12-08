// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ClientCredentialsConfig configures a [ClientCredentials] source.
type ClientCredentialsConfig struct {
	TokenURL     string
	ClientID     string
	ClientSecret string

	// Scopes are sent space-separated in the scope field. Leave it empty to
	// get the default scopes of the client.
	Scopes []string

	// Params are extra form fields sent with each request, such as
	// audience or resource.
	Params url.Values

	// AuthStyle defaults to [AuthAutoDetect].
	AuthStyle AuthStyle

	// HTTPClient defaults to [http.DefaultClient].
	HTTPClient *http.Client
}

// ClientCredentials returns a [Source] for the OAuth2 client credentials
// grant (RFC 6749 §4.4).
//
// Each call posts grant_type=client_credentials to cfg.TokenURL. Wrap it in a
// [Cache] to reuse the token until it expires.
func ClientCredentials(cfg ClientCredentialsConfig) Source[Token] {
	endpoint := newTokenEndpoint(cfg.TokenURL, cfg.ClientID, cfg.ClientSecret, cfg.AuthStyle, cfg.HTTPClient)

	form := url.Values{}
	for k, v := range cfg.Params {
		form[k] = append([]string(nil), v...)
	}
	form.Set("grant_type", "client_credentials")
	if len(cfg.Scopes) > 0 {
		form.Set("scope", strings.Join(cfg.Scopes, " "))
	}

	return func(ctx context.Context) (Token, time.Time, error) {
		token, err := endpoint.exchange(ctx, form)
		if err != nil {
			return Token{}, time.Time{}, err
		}

		return token, token.Expiry, nil
	}
}

// RefreshTokenConfig configures a [RefreshToken] source.
type RefreshTokenConfig struct {
	TokenURL     string
	ClientID     string
	ClientSecret string

	// RefreshToken is the refresh token to start from.
	RefreshToken string

	// Scopes, when set, ask for a narrower scope than the original grant.
	Scopes []string

	// OnRotate is called when the server returns a new refresh token, with the
	// new token. Use it to persist the refresh token. The server has already
	// replaced the old refresh token, so the source keeps the new one even if
	// saving it fails: report that failure from OnRotate.
	OnRotate func(Token)

	// AuthStyle defaults to [AuthAutoDetect].
	AuthStyle AuthStyle

	// HTTPClient defaults to [http.DefaultClient].
	HTTPClient *http.Client
}

// RefreshToken returns a [Source] for the OAuth2 refresh token grant
// (RFC 6749 §6).
//
// Each call exchanges the current refresh token for an access token. When the
// response carries a new refresh token, the source uses it for the next call
// and passes the token to cfg.OnRotate. Wrap the source in a [Cache] to reuse
// the access token until it expires.
//
// A [TokenError] with Code "invalid_grant" means the refresh token is no
// longer valid: the user must authorize again.
func RefreshToken(cfg RefreshTokenConfig) Source[Token] {
	endpoint := newTokenEndpoint(cfg.TokenURL, cfg.ClientID, cfg.ClientSecret, cfg.AuthStyle, cfg.HTTPClient)

	var mu sync.Mutex
	current := cfg.RefreshToken
	scope := strings.Join(cfg.Scopes, " ")

	return func(ctx context.Context) (Token, time.Time, error) {
		mu.Lock()
		defer mu.Unlock()

		form := url.Values{}
		form.Set("grant_type", "refresh_token")
		form.Set("refresh_token", current)
		if scope != "" {
			form.Set("scope", scope)
		}

		token, err := endpoint.exchange(ctx, form)
		if err != nil {
			return Token{}, time.Time{}, err
		}

		switch token.RefreshToken {
		case "":
			token.RefreshToken = current
		case current:
		default:
			current = token.RefreshToken
			if cfg.OnRotate != nil {
				cfg.OnRotate(token)
			}
		}

		return token, token.Expiry, nil
	}
}
