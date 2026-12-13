---
title: Security schemes
weight: 30
description: |
  Server-side authenticator implementations — Basic, API key, Bearer,
  OAuth2 — and their context-aware *Ctx variants.
---

[`security`](https://pkg.go.dev/github.com/go-openapi/runtime/security)
ships ready-made `runtime.Authenticator` implementations for the four
auth flavours OpenAPI 2.0 understands. Each comes in two shapes — a
plain variant and a `*Ctx` variant that threads `context.Context`
through to your authenticate function.

## The user-supplied callback

You don't implement `Authenticator` directly — you implement a
verification callback and pass it to one of the constructors below.
The runtime handles the wire-format details (header parsing, scheme
selection, scope handling, etc.).

| Constructor                                       | Your callback signature                                                                  |
|---------------------------------------------------|------------------------------------------------------------------------------------------|
| `BasicAuth(fn)` / `BasicAuthRealm(realm, fn)`     | `func(user, password string) (principal any, err error)`                                 |
| `BasicAuthCtx(fn)` / `BasicAuthRealmCtx(…)`       | `func(ctx, user, password) (ctx, principal, err)`                                        |
| `APIKeyAuth(name, in, fn)`                        | `func(token string) (principal, err)`                                                    |
| `APIKeyAuthCtx(name, in, fn)`                     | `func(ctx, token) (ctx, principal, err)`                                                 |
| `BearerAuth(name, fn)` *(OAuth2)*                 | `func(token string, scopes []string) (principal, err)`                                   |
| `BearerAuthCtx(name, fn)` *(OAuth2)*              | `func(ctx, token, scopes) (ctx, principal, err)`                                         |

A successful callback returns the authenticated principal — typed
however your application likes. The principal is then handed to any
configured `Authorizer` and stashed in the request context (read with
`middleware.SecurityPrincipalFrom`; see
[Reading the principal back](#reading-the-principal-back) for where
that works).

The error your callback returns goes to the response as-is. Return an
`errors.Error` to pick the status, as the examples on this page do
with `errors.Unauthenticated(...)` (401). A plain `error` such as
`fmt.Errorf(...)` comes out as a 500.

### Callbacks that need the request — `HTTPAuthenticator` / `ScopedAuthenticator`

The constructors above pass your callback the credential only. Two
lower-level constructors pass it the request:

| Constructor                     | Your callback signature                                         |
|---------------------------------|-----------------------------------------------------------------|
| `HTTPAuthenticator(fn)`         | `func(r *http.Request) (applies bool, principal any, err error)` |
| `ScopedAuthenticator(fn)`       | `func(sr *security.ScopedAuthRequest) (applies bool, principal any, err error)` |

`ScopedAuthRequest` has two fields: `Request *http.Request` and
`RequiredScopes []string` (the scopes the operation declares for this
scheme). Return `applies == false` when the request carries no
credential for this scheme; the runtime then answers 401 or tries the
next security requirement.

You can keep a built-in authenticator for the parsing and wrap it to
see the request, for example to log calls without an API key:

```go
apiKey := security.APIKeyAuth("X-API-Key", "header", checkKey)

api.RegisterAuth("key", security.HTTPAuthenticator(func(r *http.Request) (bool, any, error) {
    applies, principal, err := apiKey.Authenticate(r)
    if !applies {
        log.Printf("%s %s: no API key", r.Method, r.URL.Path)
    }
    return applies, principal, err
}))
```

`BasicAuth*` and `APIKeyAuth*` accept the plain `*http.Request`.
`BearerAuth*` only accepts a `*ScopedAuthRequest` and returns
`(false, nil, nil)` for anything else, so wrap it with
`ScopedAuthenticator` and pass the request through unchanged:

```go
bearer := security.BearerAuth("oauth2", checkToken)

api.RegisterAuth("oauth2", security.ScopedAuthenticator(func(sr *security.ScopedAuthRequest) (bool, any, error) {
    log.Printf("%s %s: scopes %v", sr.Request.Method, sr.Request.URL.Path, sr.RequiredScopes)
    return bearer.Authenticate(sr) // pass sr, not sr.Request
}))
```

`HttpAuthenticator` is the deprecated spelling of `HTTPAuthenticator`.

## Why `*Ctx`?

Most real authenticators want request scope: a request-scoped
database handle, a tracing span, or a deadline that should propagate
into the auth lookup. The `*Ctx` constructors give your callback the
request context and let it return a (possibly enriched) context that
the runtime then attaches to the request.

{{< code file="server/security/main.go" lang="go" region="basicAuthCtx" >}}

The non-`*Ctx` variants exist for compatibility with code from before
context propagation was the norm. New code should default to `*Ctx`.

## `BasicAuth` — RFC 7617

{{< code file="server/security/main.go" lang="go" region="basicAuthSimple" >}}

`BasicAuth` reads `r.BasicAuth()` and calls your callback with the
decoded credentials. Use `BasicAuthRealm("my-realm", fn)` to set the
challenge realm advertised in `WWW-Authenticate` on failure (default:
`"API"`, from `security.DefaultRealmName`).

When the request has no `Authorization` header, the authenticator
returns `(false, nil, nil)` — "scheme does not apply" — so the next
configured scheme is tried. A non-nil error from your callback fails
the request: return `errors.Unauthenticated(...)` to get a 401, as
above; a plain `error` gives a 500.

`security.FailedBasicAuth(r)` / `FailedBasicAuthCtx(ctx)` returns the
realm name when basic auth rejected the request. It is empty when
another scheme accepted the request.

## `APIKeyAuth` — header, query or cookie

{{< code file="server/security/main.go" lang="go" region="apiKeyAuthHeader" >}}

`in` must be `"header"`, `"query"` or `"cookie"`, in any case. Anything
else **panics** at construction time (it is a programmer error). The
callback receives the raw token; an empty value short-circuits with
`(false, nil, nil)` so other schemes can apply.

For a session cookie, pass the cookie name and `"cookie"`:

{{< code file="server/security/main.go" lang="go" region="apiKeyAuthCookie" >}}

### Cookie or bearer token on the same operation

OpenAPI 3 declares a cookie API key as its own security scheme, and two
security requirements in OR let a client send either one. A Swagger 2.0
spec cannot declare `in: cookie`: the 2.0 schema allows `header` and
`query` only.

With a go-swagger server, override the generated `APIKeyAuthenticator`
hook instead. The hook builds the authenticator for every `apiKey`
scheme, so check the name first. The wrapper below tries the header
from the spec, then the `session` cookie:

{{< code file="server/security/main.go" lang="go" region="cookieOrBearer" >}}

The same callback receives both values: the `Authorization` header
value (with its `Bearer ` prefix) and the raw session ID. Tell them
apart in the callback, or pass a different callback to the cookie
authenticator.

## `ClientCertAuth` — TLS client certificate

{{< code file="server/security/main.go" lang="go" region="clientCertAuth" >}}

The callback gets the certificate of the client, once verified, and
returns the principal. `CertSubject` returns the subject, such as
`CN=billing,O=Acme`. A subject is unique within one authority only, and
some certificates carry the identity elsewhere, for example in `DNSNames`.

* A request without a certificate returns `(false, nil, nil)`, so other
  schemes can apply.
* The certificate must be verified, or the request is rejected with a 401.
  Either the TLS configuration verifies it (`VerifyClientCertIfGiven` or
  `RequireAndVerifyClientCert`), or `WithClientCAs` does. Use
  `WithClientCAs` with `RequestClientCert` to accept different authorities
  in different schemes.
* Revocation is not checked: do it in the callback if you need it.

This is a credential, checked on each request. It is not the same as a
server that requires mutual TLS (`RequireAndVerifyClientCert`), which
refuses the connection of a client without a certificate. The two are
independent: you can use either, or both.

### Behind a proxy

When a proxy terminates TLS, the server does not see the certificate of
the client. The proxy can pass it in the `Client-Cert` header
([RFC 9440](https://www.rfc-editor.org/rfc/rfc9440)):

{{< code file="server/security/main.go" lang="go" region="clientCertFromProxy" >}}

Any client can send this header, and certificates are public. The function
must return true only for a request from your proxy, and the proxy must
remove the header from the requests it receives. Other requests are
authenticated with the certificate of their connection.

The proxy verifies the certificate. Add `WithClientCAs` to verify it again:
the `Client-Cert-Chain` header then provides the intermediate certificates.

Many proxies use other headers by default, such as
`X-Forwarded-Client-Cert`. These are not supported.

## `BearerAuth` — OAuth2 / Bearer tokens

{{< code file="server/security/main.go" lang="go" region="bearerAuthScopes" >}}

The runtime extracts the token from, in order:

1. `Authorization: Bearer <token>`
2. The `access_token` query parameter
3. The `access_token` form field if `Content-Type` is
   `application/x-www-form-urlencoded` or `multipart/form-data`

That covers RFC 6750 §2.

`requiredScopes` is whatever the operation declared in its
`security:` block. Combine multiple security entries (per the spec)
and you'll see the union or intersection per call —
`RouteAuthenticator.AllScopes()` and `CommonScopes()` expose those if
you need to inspect them yourself.

The "scheme name" you pass (`"oauth2"` here) is recoverable from the
request via `security.OAuth2SchemeName(r)` /
`security.OAuth2SchemeNameCtx(ctx)`. That's the hook point for code
that needs to know *which* OAuth2 entry was applied (handy when a
spec declares multiple OAuth2 flows).

## Simple checks

Most checks only say who the caller is. These helpers turn such a
function into the `*Ctx` form:

| Helper | Your function |
|---|---|
| `CheckUserPass` | `func(ctx, user, password) (P, error)` |
| `CheckToken` | `func(ctx, token) (P, error)` |
| `CheckScopedToken` | `func(ctx, token) (P, []string, error)` |
| `CheckClientCert` | `func(ctx, cert) (P, error)` |

`P` is the type of your principal. Use `any` when you pass the result to
`BasicAuthCtx`, `APIKeyAuthCtx`, `BearerAuthCtx` or `ClientCertAuthCtx`
yourself.

With `CheckScopedToken`, return the scopes granted to the token. The
helper compares them with the scopes required by the operation, and
rejects the request with a 403 if one is missing:

{{< code file="server/security/main.go" lang="go" region="checkScopedToken" >}}

Scopes are compared as plain strings. If your `admin` scope implies
`read`, return both.

`StaticKeys` is a ready-made function for `CheckToken`: it looks an API
key up in a fixed set, in constant time. If a key of the set is empty,
most often because an environment variable is not set, every request with
an API key fails with a 500:

{{< code file="server/security/main.go" lang="go" region="staticKeys" >}}

`StaticSubjects` does the same for `CheckClientCert`, with the subject of
the certificate. Use it with one certificate authority. If a subject of
the set is empty, every request with a certificate fails with a 500.

## `WWW-Authenticate` challenges

When the request is rejected with status 401 or 403, the runtime adds
one `WWW-Authenticate` header for each scheme it tried:

| Scheme | Case | Header |
|---|---|---|
| basic | no credential, or rejected | `Basic realm="API"` |
| bearer | no token | `Bearer realm="API"` |
| bearer | your callback returns a 401 | `Bearer realm="API", error="invalid_token"` |
| bearer | your callback returns a 403 | `Bearer realm="API", error="insufficient_scope", scope="read admin"` |
| API key | any | none: no HTTP scheme is registered for API keys |

The `scope` value lists the scopes required by the operation.

A request accepted by one scheme gets no challenge, even if the
authorizer or the handler then returns an error.

To change the header, or to remove it, use a custom `ServeError`: the
runtime sets the header before it calls this function. The runtime does
not add its challenges if your middleware has already set the header.

An authenticator that you write with `HTTPAuthenticator` or
`ScopedAuthenticator` sends no challenge, unless it calls one of the
constructors above.

## Authorizer

Authentication says *who*; authorization says *may they do this?*.
Authorizer runs after a principal has been resolved.

```go
type Authorizer interface {
    Authorize(*http.Request, any) error
}
```

(see [`runtime.Authorizer`](https://pkg.go.dev/github.com/go-openapi/runtime#Authorizer))

The package ships one trivial implementation:

{{< code file="server/security/main.go" lang="go" region="registerAuthorized" >}}

Anything more interesting (RBAC, ABAC, OPA / casbin / your own…) you
write yourself. A non-nil return blocks the request:

- A return value implementing `errors.Error` is propagated as-is.
- Any other error is wrapped as `errors.New(403, err.Error())`.

The single `Authorize` call on `Context` ([core / interfaces](../../core/interfaces/#server-lifecycle--where-each-interface-fires))
runs `Authenticator` and `Authorizer` in sequence — `Authorizer` only
runs if the authenticator returned a principal.

## Composing schemes — `RouteAuthenticators`

A spec can declare multiple security requirements per operation. The
runtime turns each one into a `RouteAuthenticator` and groups them
into `RouteAuthenticators`. `RouteAuthenticators.Authenticate` walks
the list and:

- returns the first one that returned `(true, principal, nil)`;
- collects errors from any that applied but failed (last one wins for
  the response status);
- returns `AllowsAnonymous() == true` if no scheme was required —
  in that case the request proceeds without a principal.

You don't construct `RouteAuthenticators` directly — the runtime
builds them from your registered `Authenticator`s (typed APIs do this
in generated code; untyped APIs via `untyped.API.RegisterAuth` and
`RegisterAuthorizer`). The grouping and short-circuit semantics are worth knowing
about when you wonder why "scheme A is rejecting and scheme B never
runs": that's by design — the first applicable scheme decides.

## Reading the principal back

`Context.Authorize` stores the principal and scopes on a new request
after the `Authorizer` accepts it. Code that holds that request, or a
later copy, reads them back:

{{< code file="server/security/main.go" lang="go" region="readPrincipal" >}}

`scopes` is the `AllScopes()` of the matching `RouteAuthenticator` —
useful for audit logging that needs to record which token (or token
shape) authorised the request.

Code that holds an earlier request reads `nil`. What each place reads:

| Where                                                    | Principal                                                                                     |
|----------------------------------------------------------|-----------------------------------------------------------------------------------------------|
| go-swagger generated operation handler                   | the `principal` argument; `SecurityPrincipalFrom(params.HTTPRequest)` works too                |
| a `Responder` your handler builds                        | if it captures `params.HTTPRequest`                                                           |
| `Authorizer`                                             | the second argument of `Authorize(r, principal)`; `SecurityPrincipalFrom(r)` is still `nil` here |
| `Builder` middleware, go-swagger generated server        | `nil` before `next.ServeHTTP`; the principal after it returns (see below)                     |
| `Builder` middleware, untyped API (`ServeWithBuilder`)   | `nil`, before and after `next.ServeHTTP`                                                      |
| middleware wrapped around the whole handler              | `nil`, before and after                                                                       |

The router passes each matched request on as a copy that carries the
matched route. A go-swagger generated operation handler then copies
the authorized request into the request it received (`*r = *aCtx`).
A `Builder` middleware holds that same request, so it sees the
principal once `next.ServeHTTP` returns, as long as no middleware
between it and the handler replaces the request (`r.WithContext`).

The untyped API runs security in `newSecureAPI`, which passes a new
request to the operation and leaves the `Builder`'s request alone.
An untyped `OperationHandler` gets the bound parameters only, not the
request. With the untyped API, read the principal in the `Authorizer`.

Middleware outside the router (around `Context.APIHandler`, or
go-swagger's `setupGlobalMiddleware`) never sees the routed copy. To
log the principal there, have it put a pointer in the context before
calling `next`, and fill it in from the `Authorizer` or the handler:
see the
[FAQ recipe](../../../tutorials/faq/#how-do-i-share-context-values-across-middlewares-when-using-an-external-router).

## Bypassing authentication entirely — `SetSkipAuth` (dev only)

Some development and end-to-end testing workflows want to exercise
secured operations without standing up a real identity provider. A
pass-all `Authenticator` still threads through scheme resolution,
principal extraction, and `Authorizer`, which can defeat the point.
For those workflows the runtime exposes a hard short-circuit on
`Context.Authorize` that resolves every request to
`(nil principal, request unchanged, nil error)` — skipping both
authentication and authorization.

> **This is a footgun.** Enabling it disables security for *every*
> operation in the server. It MUST NOT be reachable from a production
> binary.

To prevent accidental — or malicious — enablement in production, the
bypass is gated by a Go **build tag** rather than a runtime flag.
Default builds do not contain the bypass code path at all (the symbol
`middleware.SetSkipAuth` does not exist in the resulting binary), so
no in-process tampering, environment variable, or configuration file
can turn it on.

### Building with the bypass available

Pass the `openapi_unsafe_skipauth` build tag to `go build` /
`go test`:

```sh
go build -tags openapi_unsafe_skipauth ./...
go test  -tags openapi_unsafe_skipauth ./...
```

Without the tag, the package compiles its production `Authorize`
implementation and `SetSkipAuth` is undefined — any code that
references it fails to compile. That is the intended ergonomics:
production CI pipelines that do not pass the tag cannot accidentally
ship a binary with the bypass available.

### Enabling at runtime (tagged builds only)

`middleware.SetSkipAuth(bool)` is a package-level toggle backed by a
`sync/atomic.Bool`, safe to call from any goroutine.

```go
//go:build openapi_unsafe_skipauth

package main

import "github.com/go-openapi/runtime/middleware"

func main() {
    middleware.SetSkipAuth(true)  // logs a loud WARNING to stderr
    defer middleware.SetSkipAuth(false)
    // ... run the dev server / e2e harness ...
}
```

`SetSkipAuth(true)` prints a `WARNING` line via `log.Println` every
time it is called, naming the bypass explicitly. The warning is
intentional and not suppressible — the goal is to make accidental
enablement visible in any log scrape.

### Scope and guarantees

- **Scope**: the short-circuit lives on `Context.Authorize`, which is
  the single chokepoint both untyped APIs and `go-swagger`-generated
  servers call into. Enabling the bypass therefore covers both flows.
- **Default state**: even with the tag enabled at compile time, the
  bypass is **off** until `SetSkipAuth(true)` is called.
- **Symbol absence**: in a default build, `nm` against the binary
  shows zero `SkipAuth*` symbols. That is verified by a dedicated CI
  workflow (`.github/workflows/skipauth-test.yml`) that exercises the
  tagged build path on every PR.

### When to use the bypass vs. a pass-all authenticator

| Goal                                                  | Use                                                          |
|-------------------------------------------------------|--------------------------------------------------------------|
| Local dev / e2e where auth wiring is out of scope     | `SetSkipAuth(true)` under the build tag                      |
| Tests that need a *specific* principal to be present  | A pass-all `Authenticator` returning a fixture principal     |
| Production with anonymous access for selected routes  | Mark those operations with no `security:` requirement        |
