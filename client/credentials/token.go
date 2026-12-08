// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxTokenResponse caps the size of a token endpoint response.
const maxTokenResponse = 1 << 20 // 1 MiB

// Token is an OAuth2 access token, as returned by a token endpoint (RFC 6749 §5.1).
type Token struct {
	AccessToken string

	// TokenType is the token_type returned by the server, usually "Bearer".
	TokenType string

	// RefreshToken is empty when the server does not return one.
	RefreshToken string

	// Expiry is zero when the server does not return expires_in.
	Expiry time.Time
}

// TokenError is an error response from a token endpoint (RFC 6749 §5.2).
//
// Code is empty when the response body is not a JSON error object.
// Use [errors.As] to inspect it: Code "invalid_grant" from a [RefreshToken]
// source means the refresh token is no longer valid.
type TokenError struct {
	StatusCode  int
	Code        string
	Description string
	URI         string
}

func (e *TokenError) Error() string {
	msg := fmt.Sprintf("oauth2: token endpoint returned %d", e.StatusCode)
	if e.Code != "" {
		msg += ": " + e.Code
	}
	if e.Description != "" {
		msg += ": " + e.Description
	}

	return msg
}

// AuthStyle selects how a client sends its client_id and client_secret to a
// token endpoint (RFC 6749 §2.3.1).
type AuthStyle int

const (
	// AuthAutoDetect tries [AuthInHeader] first, then [AuthInParams] if the
	// server answers 400 or 401, and keeps the style that worked.
	AuthAutoDetect AuthStyle = iota

	// AuthInHeader sends HTTP Basic authentication.
	AuthInHeader

	// AuthInParams sends client_id and client_secret as form fields.
	AuthInParams
)

// tokenEndpoint posts grant requests to a token URL.
type tokenEndpoint struct {
	url          string
	clientID     string
	clientSecret string
	client       *http.Client

	mu    sync.Mutex
	style AuthStyle
}

func newTokenEndpoint(tokenURL, clientID, clientSecret string, style AuthStyle, client *http.Client) *tokenEndpoint {
	if client == nil {
		client = http.DefaultClient
	}

	return &tokenEndpoint{
		url:          tokenURL,
		clientID:     clientID,
		clientSecret: clientSecret,
		client:       client,
		style:        style,
	}
}

// exchange posts form to the token endpoint and parses the token in the response.
func (e *tokenEndpoint) exchange(ctx context.Context, form url.Values) (Token, error) {
	if e.url == "" {
		return Token{}, errors.New("oauth2: empty token URL")
	}

	e.mu.Lock()
	style := e.style
	e.mu.Unlock()

	if style != AuthAutoDetect {
		return e.post(ctx, form, style)
	}

	token, err := e.post(ctx, form, AuthInHeader)
	if err == nil {
		e.setStyle(AuthInHeader)

		return token, nil
	}

	var tokenErr *TokenError
	if !errors.As(err, &tokenErr) || (tokenErr.StatusCode != http.StatusBadRequest && tokenErr.StatusCode != http.StatusUnauthorized) {
		return Token{}, err
	}

	token, err = e.post(ctx, form, AuthInParams)
	if err == nil {
		e.setStyle(AuthInParams)
	}

	return token, err
}

func (e *tokenEndpoint) setStyle(style AuthStyle) {
	e.mu.Lock()
	e.style = style
	e.mu.Unlock()
}

func (e *tokenEndpoint) post(ctx context.Context, form url.Values, style AuthStyle) (Token, error) {
	body := maps.Clone(form)
	if body == nil {
		body = url.Values{}
	}
	if style == AuthInParams {
		body.Set("client_id", e.clientID)
		if e.clientSecret != "" {
			body.Set("client_secret", e.clientSecret)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url, strings.NewReader(body.Encode()))
	if err != nil {
		return Token{}, fmt.Errorf("oauth2: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if style == AuthInHeader {
		// RFC 6749 §2.3.1: form-encode the client id and secret before Basic encoding.
		req.SetBasicAuth(url.QueryEscape(e.clientID), url.QueryEscape(e.clientSecret))
	}

	resp, err := e.client.Do(req)
	if err != nil {
		return Token{}, fmt.Errorf("oauth2: %w", err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenResponse+1))
	if err != nil {
		return Token{}, fmt.Errorf("oauth2: reading token response: %w", err)
	}
	if len(data) > maxTokenResponse {
		return Token{}, fmt.Errorf("oauth2: token response exceeds %d bytes", maxTokenResponse)
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return Token{}, parseTokenError(resp.StatusCode, data)
	}

	return parseToken(resp.Header.Get("Content-Type"), data, time.Now())
}

// tokenResponse is the JSON body of a successful token response.
// ExpiresIn is a json.Number because some servers send it as a string.
//
//nolint:tagliatelle // RFC 6749 §5.1 fixes these field names
type tokenResponse struct {
	AccessToken  string      `json:"access_token"`
	TokenType    string      `json:"token_type"`
	RefreshToken string      `json:"refresh_token"`
	ExpiresIn    json.Number `json:"expires_in"`
}

func parseToken(contentType string, data []byte, now time.Time) (Token, error) {
	var raw tokenResponse

	mediaType, _, _ := mime.ParseMediaType(contentType)
	switch mediaType {
	case "application/x-www-form-urlencoded", "text/plain":
		values, err := url.ParseQuery(string(data))
		if err != nil {
			return Token{}, fmt.Errorf("oauth2: parsing token response: %w", err)
		}
		raw = tokenResponse{
			AccessToken:  values.Get("access_token"),
			TokenType:    values.Get("token_type"),
			RefreshToken: values.Get("refresh_token"),
			ExpiresIn:    json.Number(values.Get("expires_in")),
		}
	default:
		if err := json.Unmarshal(data, &raw); err != nil {
			return Token{}, fmt.Errorf("oauth2: parsing token response: %w", err)
		}
	}

	if raw.AccessToken == "" {
		return Token{}, errors.New("oauth2: token response has no access_token")
	}

	token := Token{
		AccessToken:  raw.AccessToken,
		TokenType:    raw.TokenType,
		RefreshToken: raw.RefreshToken,
	}

	if raw.ExpiresIn != "" {
		seconds, err := strconv.ParseInt(raw.ExpiresIn.String(), 10, 64)
		if err != nil {
			return Token{}, fmt.Errorf("oauth2: invalid expires_in %q", raw.ExpiresIn)
		}
		if seconds > 0 {
			token.Expiry = now.Add(time.Duration(seconds) * time.Second)
		}
	}

	return token, nil
}

func parseTokenError(status int, data []byte) error {
	tokenErr := &TokenError{StatusCode: status}

	//nolint:tagliatelle // RFC 6749 §5.2 fixes these field names
	var raw struct {
		Code        string `json:"error"`
		Description string `json:"error_description"`
		URI         string `json:"error_uri"`
	}
	if json.Unmarshal(data, &raw) == nil {
		tokenErr.Code = raw.Code
		tokenErr.Description = raw.Description
		tokenErr.URI = raw.URI
	}

	return tokenErr
}
