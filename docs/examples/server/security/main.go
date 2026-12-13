// SPDX-License-Identifier: Apache-2.0

// Command security backs the snippets on the doc-site
// "Security schemes" page. Each function below is the source of a
// `{{< code region="..." >}}` include; the package as a whole compiles
// and lints so the snippets cannot rot silently.
//
// `go run .` exercises the non-blocking demos (wiring registration).
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/netip"
	"os"

	"github.com/go-openapi/errors"
	"github.com/go-openapi/loads"
	"github.com/go-openapi/runtime"
	"github.com/go-openapi/runtime/middleware"
	"github.com/go-openapi/runtime/middleware/untyped"
	"github.com/go-openapi/runtime/security"
)

// --- Stubs (excluded from rendered snippets) ------------------------

// doc is a placeholder OpenAPI document. Snippets pretend it was loaded
// from disk; the demo wires a freshly-constructed empty spec so the
// program compiles and runs.
var doc *loads.Document

// appPrincipal stands in for whatever the application returns from
// authentication (e.g. *models.Principal).
type appPrincipal struct {
	ID     string
	Email  string
	scopes []string
}

// HasScopes reports whether the principal carries every required scope.
func (p *appPrincipal) HasScopes(required []string) bool {
	have := make(map[string]struct{}, len(p.scopes))
	for _, s := range p.scopes {
		have[s] = struct{}{}
	}
	for _, s := range required {
		if _, ok := have[s]; !ok {
			return false
		}
	}
	return true
}

// fakeStore stands in for an application-supplied user / token store.
type fakeStore struct{}

func (fakeStore) AuthenticateBasic(_ context.Context, user, _ string) (*appPrincipal, error) {
	if user == "" {
		return nil, errors.Unauthenticated("basic")
	}
	return &appPrincipal{ID: user, Email: user + "@example.com"}, nil
}

func (fakeStore) AuthenticateAPIKey(token string) (*appPrincipal, error) {
	if token == "" {
		return nil, errors.Unauthenticated("api-key")
	}
	return &appPrincipal{ID: token}, nil
}

var store = fakeStore{}

// fakeTokens stands in for a JWT / opaque-token verifier.
type fakeTokens struct{}

func (fakeTokens) Verify(token string) (*appPrincipal, bool) {
	if token == "" {
		return nil, false
	}
	return &appPrincipal{ID: token, scopes: []string{"read:pets"}}, true
}

var tokens = fakeTokens{}

// auditPkg stands in for an application-supplied audit / tracing
// context helper — the doc snippet calls `audit.WithUser(ctx, id)`.
type auditPkg struct{}

type auditKey struct{}

func (auditPkg) WithUser(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, auditKey{}, id)
}

var audit = auditPkg{}

// use silences "declared and not used" diagnostics for snippet-local
// values that exist only to make the demo compile.
func use(_ ...any) {}

func main() {
	basicAuthCtx()
	basicAuthSimple()
	apiKeyAuthHeader()
	apiKeyAuthCookie()
	cookieOrBearer()
	clientCertAuth()
	clientCertFromProxy()
	bearerAuthScopes()
	checkScopedToken()
	staticKeys()
	registerAuthorized()
	readPrincipal(nil)
}

// --- Snippets -------------------------------------------------------

func basicAuthCtx() {
	// snippet:basicAuthCtx
	authn := security.BasicAuthCtx(func(ctx context.Context, user, pass string) (context.Context, any, error) {
		// request-scoped DB call honours ctx cancellation
		principal, err := store.AuthenticateBasic(ctx, user, pass)
		if err != nil {
			return ctx, nil, err
		}
		// enrich the context for downstream handlers
		ctx = audit.WithUser(ctx, principal.ID)
		return ctx, principal, nil
	})
	// endsnippet:basicAuthCtx

	use(authn)
}

func basicAuthSimple() {
	// snippet:basicAuthSimple
	// principal type is up to you
	type Principal struct {
		ID    string
		Email string
	}

	authn := security.BasicAuth(func(user, _ string) (any, error) {
		if user == "" {
			return nil, errors.Unauthenticated("basic")
		}
		return Principal{ID: user, Email: user + "@example.com"}, nil
	})
	// endsnippet:basicAuthSimple

	use(authn)
}

func apiKeyAuthHeader() {
	// snippet:apiKeyAuthHeader
	authn := security.APIKeyAuth("X-Api-Key", "header",
		func(token string) (any, error) {
			return store.AuthenticateAPIKey(token)
		},
	)
	// endsnippet:apiKeyAuthHeader

	use(authn)
}

func apiKeyAuthCookie() {
	// snippet:apiKeyAuthCookie
	authn := security.APIKeyAuth("session", "cookie",
		func(sessionID string) (any, error) {
			return store.AuthenticateAPIKey(sessionID)
		},
	)
	// endsnippet:apiKeyAuthCookie

	use(authn)
}

func clientCertAuth() {
	partnerCAs := x509.NewCertPool()

	// snippet:clientCertAuth
	// the server asks for a certificate, and accepts connections without one
	tlsConfig := &tls.Config{
		MinVersion: tls.VersionTLS12,
		ClientAuth: tls.RequestClientCert,
	}

	authn := security.ClientCertAuth(func(cert *x509.Certificate) (any, error) {
		return security.CertSubject(cert), nil
	}, security.WithClientCAs(partnerCAs))
	// endsnippet:clientCertAuth

	use(tlsConfig, authn)
}

func clientCertFromProxy() {
	// snippet:clientCertFromProxy
	proxy := netip.MustParsePrefix("10.0.0.0/28")

	authn := security.ClientCertAuth(func(cert *x509.Certificate) (any, error) {
		return security.CertSubject(cert), nil
	}, security.WithClientCertHeader(func(r *http.Request) bool {
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		return err == nil && proxy.Contains(peer.Addr().Unmap())
	}))
	// endsnippet:clientCertFromProxy

	use(authn)
}

// generatedAPI stands in for the API type go-swagger generates in
// restapi/operations. Only the hook used by the snippet is declared.
type generatedAPI struct {
	APIKeyAuthenticator func(string, string, security.TokenAuthentication) runtime.Authenticator
}

func cookieOrBearer() {
	api := &generatedAPI{APIKeyAuthenticator: security.APIKeyAuth}

	// snippet:cookieOrBearer
	// In configure_<name>.go: the "Bearer" scheme also accepts a session cookie.
	api.APIKeyAuthenticator = func(name, in string, authenticate security.TokenAuthentication) runtime.Authenticator {
		fromSpec := security.APIKeyAuth(name, in, authenticate)
		if name != "Authorization" {
			return fromSpec
		}

		fromCookie := security.APIKeyAuth("session", "cookie", authenticate)

		return runtime.AuthenticatorFunc(func(params any) (bool, any, error) {
			if ok, principal, err := fromSpec.Authenticate(params); ok {
				return ok, principal, err
			}

			return fromCookie.Authenticate(params)
		})
	}
	// endsnippet:cookieOrBearer

	use(api)
}

func bearerAuthScopes() {
	// snippet:bearerAuthScopes
	authn := security.BearerAuth("oauth2",
		func(token string, requiredScopes []string) (any, error) {
			principal, ok := tokens.Verify(token)
			if !ok {
				return nil, errors.Unauthenticated("bearer")
			}
			if !principal.HasScopes(requiredScopes) {
				return nil, errors.New(http.StatusForbidden, "insufficient_scope")
			}
			return principal, nil
		},
	)
	// endsnippet:bearerAuthScopes

	use(authn)
}

func checkScopedToken() {
	// snippet:checkScopedToken
	authn := security.BearerAuthCtx("oauth2", security.CheckScopedToken(
		func(_ context.Context, token string) (any, []string, error) {
			principal, ok := tokens.Verify(token)
			if !ok {
				return nil, nil, errors.Unauthenticated("bearer")
			}
			return principal, principal.scopes, nil
		},
	))
	// endsnippet:checkScopedToken

	use(authn)
}

func staticKeys() {
	if os.Getenv("ROBOT_KEY") == "" {
		// StaticKeys panics on an empty key: this demo runs only when the
		// variable is set.
		return
	}

	// snippet:staticKeys
	authn := security.APIKeyAuthCtx("X-API-Key", "header", security.CheckToken(
		security.StaticKeys(map[string]any{
			os.Getenv("ROBOT_KEY"): &appPrincipal{ID: "robot"},
		}),
	))
	// endsnippet:staticKeys

	use(authn)
}

func registerAuthorized() {
	api := untyped.NewAPI(doc).WithJSONDefaults()

	// snippet:registerAuthorized
	api.RegisterAuthorizer(security.Authorized()) // always allow
	// endsnippet:registerAuthorized

	use(api)
}

func readPrincipal(r *http.Request) {
	if r == nil {
		// readPrincipal is invoked from main() for compile coverage; the
		// snippet body itself is rendered into the docs.
		return
	}

	// snippet:readPrincipal
	principal := middleware.SecurityPrincipalFrom(r)
	scopes := middleware.SecurityScopesFrom(r)
	// endsnippet:readPrincipal

	use(principal, scopes)
}
