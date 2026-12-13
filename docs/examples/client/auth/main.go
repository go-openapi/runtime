// SPDX-License-Identifier: Apache-2.0

// Command auth backs the snippets on the doc-site
// "Client / Authentication" page. Each function below is the source of a
// `{{< code region="..." >}}` include; the package as a whole compiles
// and lints so the snippets cannot rot silently.
//
// `go run .` exercises the non-blocking demos (wiring registration).
package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/runtime/client"
	"github.com/go-openapi/runtime/client/credentials"
	"github.com/go-openapi/strfmt"
)

// --- Stubs (excluded from rendered snippets) ------------------------

// rt is a placeholder client runtime. Snippets pretend it was built
// via client.New(...); the demo wires a fresh empty runtime so the
// program compiles and runs.
var rt = client.New("example.com", "/", []string{"https"})

// op is a placeholder per-operation client request descriptor.
var op = &runtime.ClientOperation{}

// token, accessToken and apiKey stand in for opaque credentials read
// from configuration or a secret manager.
const (
	token       = "demo-token"
	accessToken = "demo-access-token"
	apiKey      = "demo-api-key" //nolint:gosec // doc example fixture
)

// fetchToken stands in for a call to a token endpoint or a secret store.
func fetchToken(_ context.Context) (string, error) { return token, nil }

// clientID, clientSecret and refreshToken stand in for OAuth2 client
// registration data read from configuration.
const (
	clientID     = "demo-client"
	clientSecret = "demo-secret"
	refreshToken = "demo-refresh"
	tokenURL     = "https://auth.example.com/oauth2/token" //nolint:gosec // G101 matches the name; a URL is not a secret
	tokenTTL     = 15 * time.Minute
)

// loginURL, user and password stand in for the login endpoint of a
// cookie-based API and the account read from configuration.
const (
	loginURL = "https://api.example.com/login"
	user     = "alice"
	password = "demo-password"
)

// saveRefreshToken stands in for writing the rotated refresh token to storage.
func saveRefreshToken(string) error { return nil }

// fetchSigningKey stands in for a lookup in a secret store that returns the
// current signing key and when it rotates.
func fetchSigningKey(_ context.Context) (hmacKey, time.Time, error) {
	return hmacKey{ID: "key-1", Secret: []byte("shared-secret")}, time.Now().Add(time.Hour), nil
}

// use silences "declared and not used" diagnostics for snippet-local
// values that exist only to make the demo compile.
func use(_ ...any) {}

func main() {
	attachAuth()
	basicAuth()
	apiKeyAuth()
	bearerAuth()
	composeAuth()
	contextAuth()
	clientCredentialsAuth()
	refreshTokenAuth()
	sessionCookiesAuth()
	sessionCookieAuth(credentials.SessionConfig{})
	cachedBearerAuth()
	passThroughAuth()
	useHMAC()
}

// --- Snippets -------------------------------------------------------

func attachAuth() {
	// snippet:attachAuth
	// 1. Per operation — overrides the runtime default
	op.AuthInfo = client.BearerToken(token)

	// 2. Per runtime — used when the operation does not set its own
	rt.DefaultAuthentication = client.BasicAuth("alice", "s3cret")
	// endsnippet:attachAuth
}

func basicAuth() {
	// snippet:basicAuth
	rt.DefaultAuthentication = client.BasicAuth("alice", "s3cret")
	// endsnippet:basicAuth
}

func apiKeyAuth() {
	// snippet:apiKeyAuth
	// As an HTTP header
	rt.DefaultAuthentication = client.APIKeyAuth("X-Api-Key", "header", apiKey)

	// Or as a query parameter
	rt.DefaultAuthentication = client.APIKeyAuth("api_key", "query", apiKey)

	// Or as a cookie
	rt.DefaultAuthentication = client.APIKeyAuth("session", "cookie", apiKey)
	// endsnippet:apiKeyAuth
}

func bearerAuth() {
	// snippet:bearerAuth
	rt.DefaultAuthentication = client.BearerToken(accessToken)
	// endsnippet:bearerAuth
}

func composeAuth() {
	// snippet:composeAuth
	rt.DefaultAuthentication = client.Compose(
		client.APIKeyAuth("X-Api-Key", "header", apiKey),
		client.BearerToken(accessToken),
	)
	// endsnippet:composeAuth
}

func contextAuth() {
	// snippet:contextAuth
	rt.DefaultAuthentication = runtime.ClientAuthInfoWriterContextFunc(
		func(ctx context.Context, r runtime.ClientRequest, _ strfmt.Registry) error {
			tok, err := fetchToken(ctx) // ctx carries the request deadline
			if err != nil {
				return err
			}

			return r.SetHeaderParam(runtime.HeaderAuthorization, "Bearer "+tok)
		})
	// endsnippet:contextAuth
}

func clientCredentialsAuth() {
	// snippet:clientCredentials
	tokens := credentials.New(credentials.ClientCredentials(credentials.ClientCredentialsConfig{
		TokenURL:     tokenURL,
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Scopes:       []string{"read", "write"},
	}))
	rt.DefaultAuthentication = credentials.OAuth2(tokens)
	// endsnippet:clientCredentials
}

func refreshTokenAuth() {
	// snippet:refreshToken
	tokens := credentials.New(credentials.RefreshToken(credentials.RefreshTokenConfig{
		TokenURL:     tokenURL,
		ClientID:     clientID,
		RefreshToken: refreshToken, // loaded from storage
		OnRotate: func(t credentials.Token) {
			if err := saveRefreshToken(t.RefreshToken); err != nil {
				log.Printf("could not save the new refresh token: %v", err)
			}
		},
	}))
	rt.DefaultAuthentication = credentials.OAuth2(tokens)
	// endsnippet:refreshToken
}

func sessionCookiesAuth() {
	// snippet:sessionCookies
	session := credentials.New(credentials.SessionCookies(credentials.SessionConfig{
		NewRequest: func(ctx context.Context) (*http.Request, error) {
			form := url.Values{"user": {user}, "password": {password}}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, loginURL, strings.NewReader(form.Encode()))
			if err != nil {
				return nil, err
			}
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

			return req, nil
		},
		Names: []string{"session"},
	}))
	rt.DefaultAuthentication = credentials.Cookies(session)
	// endsnippet:sessionCookies
}

func sessionCookieAuth(login credentials.SessionConfig) {
	// snippet:sessionCookie
	session := credentials.New(credentials.SessionCookie("session", login))
	rt.DefaultAuthentication = credentials.APIKey("session", "cookie", session)
	// endsnippet:sessionCookie
}

func cachedBearerAuth() {
	// snippet:cachedBearer
	source := func(ctx context.Context) (string, time.Time, error) {
		tok, err := fetchToken(ctx)
		return tok, time.Now().Add(tokenTTL), err
	}
	rt.DefaultAuthentication = credentials.Bearer(credentials.New(source))
	// endsnippet:cachedBearer
}

func passThroughAuth() {
	// snippet:passThroughAuth
	op.AuthInfo = client.PassThroughAuth
	// endsnippet:passThroughAuth
}

func useHMAC() {
	keys := credentials.New(fetchSigningKey)
	rt.DefaultAuthentication = HMACSignature(keys)
	use(rt)
}

// snippet:hmacSignature

// hmacKey is a signing key and its identifier. They rotate together.
type hmacKey struct {
	ID     string
	Secret []byte
}

// HMACSignature returns a ClientAuthInfoWriter that signs the request
// body with the current HMAC-SHA256 key from keys, and attaches the
// signature plus key ID as headers.
func HMACSignature(keys *credentials.Cache[hmacKey]) runtime.ClientAuthInfoWriter {
	return runtime.ClientAuthInfoWriterContextFunc(func(ctx context.Context, r runtime.ClientRequest, _ strfmt.Registry) error {
		key, err := keys.Get(ctx)
		if err != nil {
			return err
		}

		mac := hmac.New(sha256.New, key.Secret)
		mac.Write(r.GetBody())
		sig := hex.EncodeToString(mac.Sum(nil))
		if err := r.SetHeaderParam("X-Sig-Key", key.ID); err != nil {
			return err
		}
		return r.SetHeaderParam("X-Sig", sig)
	})
}

// endsnippet:hmacSignature
