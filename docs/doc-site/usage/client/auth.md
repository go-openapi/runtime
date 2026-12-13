---
title: Authentication
weight: 20
description: |
  Attaching auth information to outgoing requests — Basic, API key,
  Bearer and OAuth2.
---

Client-side authentication is a pure encoding concern: take some
credentials, write the right header / query parameter on the outbound
request. It is decoupled from the server-side `Authenticator` /
`Authorizer` interfaces ([core / interfaces](../../core/interfaces/))
— those answer "is this request allowed?", these answer "how do I
sign it?".

## The interface — `ClientAuthInfoWriter`

```go
package runtime

type ClientAuthInfoWriter interface {
    AuthenticateRequest(ClientRequest, strfmt.Registry) error
}

type ClientAuthInfoWriterFunc func(ClientRequest, strfmt.Registry) error
```

See [`runtime.ClientAuthInfoWriter`](https://pkg.go.dev/github.com/go-openapi/runtime#ClientAuthInfoWriter)
for the authoritative definition. A writer may also implement
[`runtime.ClientAuthInfoWriterContext`](https://pkg.go.dev/github.com/go-openapi/runtime#ClientAuthInfoWriterContext)
to receive the request context: see [Using the request context](#using-the-request-context). Anything with that signature can be
used as auth. The `ClientRequest` argument exposes `SetHeaderParam`,
`SetQueryParam`, `SetBodyParam` — i.e. the same surface generated
parameter types use to encode themselves.

## Where to attach it

Two places, with predictable precedence:

{{< code file="client/auth/main.go" lang="go" region="attachAuth" >}}

The runtime calls the operation's `AuthInfo` if set, otherwise the
runtime's `DefaultAuthentication`. Either may be nil for unauthenticated
endpoints.

## Built-in helpers

All four return a ready-to-use `ClientAuthInfoWriter`.

### `BasicAuth(user, password)` — RFC 7617

{{< code file="client/auth/main.go" lang="go" region="basicAuth" >}}

Sets `Authorization: Basic <base64(user:password)>`.

### `APIKeyAuth(name, in, value)` — RFC-undefined but ubiquitous

{{< code file="client/auth/main.go" lang="go" region="apiKeyAuth" >}}

`in` is `"header"`, `"query"` or `"cookie"`, in any case. With
`"cookie"`, the writer adds `name=value` to the `Cookie` header and keeps
the cookies already set there.

For any other value of `in`, and for a cookie name or value that
[`http.Cookie.Valid`](https://pkg.go.dev/net/http#Cookie.Valid) rejects,
the request fails with an error before it is sent.

### `BearerToken(token)` — RFC 6750 OAuth2 access tokens

{{< code file="client/auth/main.go" lang="go" region="bearerAuth" >}}

Sets `Authorization: Bearer <token>`. The token is fixed when the
writer is built. For a token that expires, see
[Credentials that expire](#credentials-that-expire).

### `Compose(auths…)` — combine multiple writers

For APIs that require more than one credential header on the same
request — say an API key plus a bearer token — chain them:

{{< code file="client/auth/main.go" lang="go" region="composeAuth" >}}

Nil writers in the list are skipped silently. The first non-nil
writer that returns an error short-circuits the chain. `Compose` passes
the request context and the `strfmt.Registry` on to each writer.

### `PassThroughAuth` — explicit "no auth"

A no-op writer. Use it when the operation requires *some* writer
(for instance because it's defined as `security: [[]]` in the spec)
but no actual credential should be attached.

{{< code file="client/auth/main.go" lang="go" region="passThroughAuth" >}}

## Using the request context

A writer that fetches its credentials at request time — from a token
endpoint, a secret store, a session — needs the request context to
honour cancellation and deadlines. Implement
`runtime.ClientAuthInfoWriterContext`, or wrap a function with
`runtime.ClientAuthInfoWriterContextFunc`:

{{< code file="client/auth/main.go" lang="go" region="contextAuth" >}}

The runtime calls `AuthenticateRequestContext` when the writer has it,
and `AuthenticateRequest` otherwise. The context derives from the one
passed to `SubmitContext` (or the generated `…Context` methods), with
the request timeout applied: time spent fetching a token counts against
that timeout.

A `ClientAuthInfoWriterContextFunc` also works where only a plain
`ClientAuthInfoWriter` is called: it then runs with `context.Background()`.

## Credentials that expire

The helpers above take credentials fixed when the writer is built. The
[`client/credentials`](https://pkg.go.dev/github.com/go-openapi/runtime/client/credentials)
package fetches them at request time instead, and caches them until
they expire.

A `credentials.Source[T]` is a function that returns a credential and
its expiry. `credentials.New` wraps it in a `Cache[T]`:

* `Get` returns the cached value until 10 seconds before expiry
  (change it with `WithLeeway`), then calls the source again;
* concurrent requests wait for a single call to the source;
* a failed call is not cached: the next request tries again;
* `Invalidate` drops the value, for example after the server rejects
  a revoked token.

For a credential that does not change, `credentials.Static(value)`
returns a `Cache[T]` that always holds `value`. If the value is empty,
for example because an environment variable is not set, the request
fails before it is sent.

The writers `credentials.Bearer`, `credentials.APIKey`,
`credentials.Basic` and `credentials.OAuth2` read a cache on each
request:

{{< code file="client/auth/main.go" lang="go" region="cachedBearer" >}}

The fetch runs with the request context, so it counts against the
request timeout.

### OAuth2 client credentials

`credentials.ClientCredentials` implements the client credentials grant
([RFC 6749 §4.4](https://www.rfc-editor.org/rfc/rfc6749#section-4.4)):

{{< code file="client/auth/main.go" lang="go" region="clientCredentials" >}}

### OAuth2 refresh token

`credentials.RefreshToken` exchanges a refresh token for access tokens
([RFC 6749 §6](https://www.rfc-editor.org/rfc/rfc6749#section-6)). When
the server rotates the refresh token, the source uses the new one and
calls `OnRotate`, so you can store it:

{{< code file="client/auth/main.go" lang="go" region="refreshToken" >}}

When the refresh token is no longer valid, the request fails with a
`*credentials.TokenError` whose `Code` is `"invalid_grant"`. Use
`errors.As` to detect it and ask the user to sign in again.

### Session cookies

Some APIs authenticate with a session cookie: the client posts a user and
password to a login endpoint, and sends back the cookie from the
response on each request. `credentials.SessionCookies` runs the login,
and `credentials.Cookies` adds the cookies to the `Cookie` header:

{{< code file="client/auth/main.go" lang="go" region="sessionCookies" >}}

* `NewRequest` builds the login request. The source calls it for each
  login, with the context of the request that needs the cookies.
* `Names` lists the cookies to keep. The login fails unless the
  response sets them all. Leave it empty to keep every cookie.
* The source does not follow redirects: many login endpoints set the
  cookie on a 302 or 303 response.
* The cookies expire at the earliest `Max-Age` or `Expires` among them.
  A session cookie without either never expires: call
  `session.Invalidate()` when the API answers 401.

The redirect policy of the client strips the `Cookie` header on a
redirect to another host, like the other credentials.

When the API reads only one cookie, `credentials.SessionCookie` runs the
same login and returns the value of that cookie as a string. Use it with
`credentials.APIKey`:

{{< code file="client/auth/main.go" lang="go" region="sessionCookie" >}}

For a single cookie you already hold, such as a token from a secret
store, use `credentials.APIKey(name, "cookie", cache)`.

### OAuth2 authorization code (example)

The runtime has no helper for the authorization code flow
([RFC 6749 §4.1](https://www.rfc-editor.org/rfc/rfc6749#section-4.1))
yet. The example command
[`docs/examples/client/authcode`](https://github.com/go-openapi/runtime/tree/master/docs/examples/client/authcode)
builds one on top of `credentials.Source` with the standard library:

* PKCE with `S256` ([RFC 7636](https://www.rfc-editor.org/rfc/rfc7636));
* a loopback redirect on `127.0.0.1` with a random port
  ([RFC 8252 §7.3](https://www.rfc-editor.org/rfc/rfc8252#section-7.3));
* a random `state`, checked on the redirect.

Wire it like the other sources. `Login` blocks until the user signs in:

{{< code file="client/authcode/main.go" lang="go" region="authCodeLogin" >}}

`Login` returns a source that gives back the token from the code
exchange on its first call, and refreshes it with
`credentials.RefreshToken` after that. The cache refreshes the token
before it expires, so the user signs in once per run:

{{< code file="client/authcode/main.go" lang="go" region="authCodeSource" >}}

Copy the command into your project and adapt it. The example sends
`client_secret` as a form field, and does not save the token between
runs: store `first.RefreshToken` and pass it to `credentials.RefreshToken`
directly to skip the browser next time.

### Token endpoint details

Both OAuth2 sources use only the standard library:

* the client authenticates with HTTP Basic, and falls back to
  `client_id` / `client_secret` form fields if the server answers 400
  or 401. The source keeps the method that worked. Set `AuthStyle` to
  `AuthInHeader` or `AuthInParams` to skip the detection;
* `HTTPClient` defaults to `http.DefaultClient`;
* responses are capped at 1 MiB; JSON and form-encoded responses are
  accepted;
* error responses return a `*credentials.TokenError` with the HTTP
  status and the RFC 6749 §5.2 `error` code.

If you already use `golang.org/x/oauth2`, you can also set its
`oauth2.Transport` as `Runtime.Transport`.

## Writing your own

A common case: an HMAC-signed request that needs to compute the
signature over the body, with a key that rotates. Here the key and its
ID come from a `credentials.Cache`, and the writer implements
`ClientAuthInfoWriterContext` to read it with the request context:

{{< code file="client/auth/main.go" lang="go" region="hmacSignature" >}}

The runtime calls `AuthenticateRequest` after the operation's
parameters have been bound but before the request is sent — so
`r.GetBody()` returns the encoded body for buffered payloads. For
streaming bodies (multipart, raw streams) the runtime arranges a
body-copy closure so the signer sees the bytes that will go on the
wire; see `BuildHTTPContext` in
[`client/internal/request`](https://pkg.go.dev/github.com/go-openapi/runtime/client/internal/request)
for the gory details.

A writer does not see the final URL: `r.GetPath()` returns the
operation path with its parameters filled in, without the base path,
and the host is set after the writer runs. Sign the method, path,
query and body; a scheme that must cover the host, such as
[RFC 9421](https://www.rfc-editor.org/rfc/rfc9421) with `@authority`,
needs a custom `Runtime.Transport` instead.
