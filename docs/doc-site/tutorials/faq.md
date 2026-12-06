---
title: FAQ
weight: 10
description: |
  Frequently asked questions collected from GitHub issues — quick
  answers on TLS, debugging, content types, and common gotchas.
---

Answers to common questions collected from [GitHub issues](https://github.com/go-openapi/runtime/issues).

---

## Client

### How do I disable TLS certificate verification?

Use `TLSClientOptions` with `InsecureSkipVerify`:

```go
import "github.com/go-openapi/runtime/client"

httpClient, err := client.TLSClient(client.TLSClientOptions{
    InsecureSkipVerify: true,
})
```

Then pass the resulting `*http.Client` to your transport.

> [#196](https://github.com/go-openapi/runtime/issues/196)

### Why is `request.ContentLength` zero when I send a body?

A streaming body (e.g. from `bytes.NewReader`) is sent with chunked transfer encoding.
The runtime cannot know the content length of an arbitrary stream unless you explicitly
set it on the request. If you need `ContentLength` populated, set it yourself before
submitting.

> [#253](https://github.com/go-openapi/runtime/issues/253)

### How do I read the error response body from an `APIError`?

The client's `Submit()` closes the response body after reading. To access error details,
define your error responses (including a `default` response) in the Swagger spec with a
schema. The generated client will then deserialize the error body into a typed struct
that you can access via type assertion:

```go
if apiErr, ok := err.(*mypackage.GetThingDefault); ok {
    // apiErr.Payload contains the deserialized error body
}
```

For a status the spec does not declare, the generated client returns a `*runtime.APIError`
whose `Response` field holds the `runtime.ClientResponse`. Its `Code()`, `Message()` and
`GetHeader()` work, but `Body()` fails with `http: read on closed response body`:
`SubmitContext` closes the body before it returns.

To keep the body, read it inside the response reader. Wrap `op.Reader` in a function
that takes the `*runtime.ClientOperation`; generated operation methods accept it as a
`ClientOption`:

```go
// keepErrorBody copies the body of a response the reader does not decode
// into the returned *runtime.APIError.
func keepErrorBody(op *runtime.ClientOperation) {
    next := op.Reader
    op.Reader = runtime.ClientResponseReaderFunc(func(resp runtime.ClientResponse, cons runtime.Consumer) (any, error) {
        result, err := next.ReadResponse(resp, cons)
        var apiErr *runtime.APIError
        if errors.As(err, &apiErr) {
            body, readErr := io.ReadAll(resp.Body())
            if readErr != nil {
                return nil, readErr
            }
            apiErr.Response = string(body)
        }
        return result, err
    })
}
```

Pass it to the operation method: `api.Things.GetThing(params, keepErrorBody)`. The error
then reads `getThing (status 418): "you are not authorized"`. Without a generated client,
call `keepErrorBody(op)` before `SubmitContext`.

> [#89](https://github.com/go-openapi/runtime/issues/89), [#121](https://github.com/go-openapi/runtime/issues/121)

### How do I register custom MIME types (e.g. `application/problem+json`)?

The default client runtime ships with a fixed set of consumers/producers. Register
custom ones on the transport:

```go
rt := client.New(host, basePath, schemes)
rt.Consumers["application/problem+json"] = runtime.JSONConsumer()
rt.Producers["application/problem+json"] = runtime.JSONProducer()
```

The same approach works for any non-standard MIME type such as `application/pdf`
(use `runtime.ByteStreamConsumer()`), `application/hal+json`, or
`application/vnd.error+json` (use `runtime.JSONConsumer()`).

The runtime picks the consumer from the `Content-Type` of the response. When no entry
matches, it uses the `"*/*"` entry, if there is one; `client.New` registers none. To
accept any type the server sends, register a catch-all:

```go
rt.Consumers["*/*"] = runtime.ByteStreamConsumer() // used when no other entry matches
```

The byte stream consumer fills an `io.Writer`, a `*[]byte` or a `*string`. It does not
decode JSON into a struct.

> [#31](https://github.com/go-openapi/runtime/issues/31), [#252](https://github.com/go-openapi/runtime/issues/252), [#329](https://github.com/go-openapi/runtime/issues/329)

### Why do I get "... is not supported by the TextConsumer"?

The full error reads, for example:

```text
&{0} (*models.Thing) is not supported by the TextConsumer, can be resolved by supporting TextUnmarshaler interface
```

The client picks the consumer from the `Content-Type` of the response, not from the
operation's `produces`. The server answered `text/plain`, so `runtime.TextConsumer` got
the body. It fills only a `*string` or an `encoding.TextUnmarshaler`, and fails on a
struct. An empty body does not fail: the target stays empty.

Fix the server so it sends the declared type, such as `Content-Type: application/json`.
Mock servers often forget the header. If you cannot fix the server, map `text/plain` to
the consumer you need:

```go
// The server sends JSON as text/plain:
rt.Consumers["text/plain"] = runtime.JSONConsumer()

// Or: you download text/plain into an io.Writer:
rt.Consumers["text/plain"] = runtime.ByteStreamConsumer()
```

The same error with `(*bytes.Buffer)` comes from a file download: the operation passes your
`io.Writer`, and the text consumer cannot write to it. The byte stream consumer can, and it
still fills a `*string`.

Set `DEBUG=1` to see the `Content-Type` the server sent.

> go-swagger [#1929](https://github.com/go-swagger/go-swagger/issues/1929), [#2135](https://github.com/go-swagger/go-swagger/issues/2135), [#2185](https://github.com/go-swagger/go-swagger/issues/2185)

---

## Middleware

### How do I access the authenticated Principal from an `OperationHandler`?

Use the context helpers from the `middleware` package:

```go
func myHandler(r *http.Request, params MyParams) middleware.Responder {
    principal := middleware.SecurityPrincipalFrom(r)
    route      := middleware.MatchedRouteFrom(r)
    scopes     := middleware.SecurityScopesFrom(r)
    // ...
}
```

These extract values that the middleware pipeline stored in the request context
during authentication and routing.

> [#203](https://github.com/go-openapi/runtime/issues/203)

### Can I run authentication on requests that don't match a route?

No. Authentication is determined dynamically per route from the OpenAPI spec
(each operation declares its own security requirements). The middleware pipeline
authenticates *after* routing, so unmatched requests are never authenticated.

> [#201](https://github.com/go-openapi/runtime/issues/201)

### How do I share context values across middlewares when using an external router?

The go-openapi router creates a new request context during route resolution.
Context values set after routing (e.g. during auth) are not visible to middlewares
that run before the router in the chain.

The recommended pattern is to use a pointer-based shared struct:

```go
type sharedCtx struct {
    Principal any
    // add fields as needed
}

// In your outermost middleware, before the router:
sc := &sharedCtx{}
ctx := context.WithValue(r.Context(), sharedCtxKey, sc)
next.ServeHTTP(w, r.WithContext(ctx))
// After ServeHTTP returns, sc is populated by inner middlewares.

// In an inner middleware or auth handler:
sc := r.Context().Value(sharedCtxKey).(*sharedCtx)
sc.Principal = principal // visible to the outer middleware
```

Because the struct is shared by pointer, mutations are visible regardless of
which request copy carries the context.

> [#375](https://github.com/go-openapi/runtime/issues/375)

### Can I use this library to validate requests/responses without code generation?

Yes. Use the routing and validation middleware from the `middleware` package with
an untyped API. Load your spec with `loads.Spec()`, then wire up
`middleware.NewRouter()` to get request validation against the spec without
needing go-swagger generated code. See the `middleware/untyped` package for
examples.

> [#44](https://github.com/go-openapi/runtime/issues/44)

### How do I configure Swagger UI to show multiple specs?

`SwaggerUIOpts` supports the `urls` parameter for listing multiple spec files in
the Swagger UI explore bar. Configure it instead of the single `url` parameter.

> [#316](https://github.com/go-openapi/runtime/issues/316)

---

## Documentation

### Where can I find middleware documentation?

- [GoDoc](https://pkg.go.dev/github.com/go-openapi/runtime/middleware) — API reference
- [go-swagger middleware guide](https://goswagger.io/use/middleware.html) — usage patterns
- [go-swagger FAQ](https://goswagger.io/faq/) — common questions

> [#82](https://github.com/go-openapi/runtime/issues/82)
