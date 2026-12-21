---
title: ETag revalidation
weight: 50
description: |
  Conditional GET requests with ETag and If-None-Match: declared in the
  spec, added with client.WithRevalidation, or customized for servers
  that always send a body.
---

A client that keeps a copy of a resource can ask the server to send it
again only if it has changed:

1. The server answers `200` with the resource and an `ETag` header, such as `"v1"`.
2. The client stores the resource with its ETag.
3. The next request carries `If-None-Match: "v1"`.
4. If the resource has not changed, the server answers `304 Not Modified`, with no body.
   Otherwise it answers `200` with the new resource and a new ETag.

This saves the transfer and the decoding of the body, but not the round trip.
The protocol is defined by [RFC 9110 §13][rfc9110-cond].

The runtime stores nothing and computes no ETag. Your application does both:
the server builds the ETag of a resource, and the client keeps the resources
it has received. The runtime provides three helpers:

| Helper | Side | Use it to |
|---|---|---|
| [`etag.Match`][etag-match] | Server | Compare an `If-None-Match` header with the current ETag |
| [`client.WithRevalidation`][with-revalidation] | Client | Make a request conditional when the spec declares neither the header nor the `304` |
| [`client.ErrNotModified`][err-not-modified] | Client | Detect an unchanged resource, and keep tracing spans from being marked as failed |

The snippets below come from a runnable program, in which three clients
fetch a product three times: new, unchanged, then changed.

## Declare the protocol in the spec

Declare `If-None-Match` as a header parameter, `ETag` as a response header,
and the `304` response:

{{< code file="revalidation/main.go" lang="go" region="spec" >}}

Declare `If-None-Match` as a `string`. An array with `collectionFormat: csv`
splits an ETag that contains a comma.

### Server

The handler builds the ETag from a version number of the product, and calls
`etag.Match` to choose between `304` and `200`:

{{< code file="revalidation/main.go" lang="go" region="serverHandler" >}}

`etag.Match`:

* uses the weak comparison of [RFC 9110 §8.8.3.2][rfc9110-weak]: `W/"v1"` matches `"v1"`;
* accepts a list of ETags, and `*`, which matches any resource that exists;
* returns false when the current ETag lacks its quotes, so the handler sends a full response.

With a generated server, the handler returns the generated `NewGetProductNotModified()`
responder instead of writing the `304` itself.

### Client

The client keeps each product with the ETag of the response it came from:

{{< code file="revalidation/main.go" lang="go" region="clientStore" >}}

A generated client returns the declared `304` as an error of type
`*GetProductNotModified`. On that error, the client returns its copy:

{{< code file="revalidation/main.go" lang="go" region="declaredClient" >}}

## Without the declarations: `client.WithRevalidation`

When you don't control the spec, pass `client.WithRevalidation` to the operation.
It works with any generated client, as a `ClientOption`:

{{< code file="revalidation/main.go" lang="go" region="optionClient" >}}

`WithRevalidation` reads and updates a `client.Revalidators`, which holds the
`ETag` and `Last-Modified` of the last response:

* It sends `If-None-Match` and `If-Modified-Since` when the fields are set.
  With empty fields, the request is unchanged.
* It returns `client.ErrNotModified`, without decoding a body, on a `304`,
  or on a `200` whose ETag matches the one sent. The second case covers servers
  that ignore `If-None-Match`, including those that send ETags without quotes.
* After a `200` decoded without error, the `Revalidators` holds the validators of that response.
  A failed decode leaves it unchanged, so you never pair an old resource with a new ETag.
* It applies to `GET` operations only: other methods fail before the request is sent.

`client.ErrNotModified` replaces the declared `304` response, if any, so one
`errors.Is` check works for every operation.

### Your part

* Store the resource and its `Revalidators` together, under a key that covers
  everything that changes the response: URL, parameters, `Accept`, user identity.
* Give each call its own copy of the `Revalidators`: the option writes to it.
* Drop the `Revalidators` when you drop the resource. Otherwise a `304` leaves
  nothing to return.

## Servers that always send the body

Some servers send an ETag but ignore `If-None-Match`, and always answer `200`
with the body. `WithRevalidation` handles the common case. For another rule,
wrap the reader of the operation with your own option, and return
`client.ErrNotModified` when you don't need the body:

{{< code file="revalidation/main.go" lang="go" region="customOption" >}}

Skipping the reader always saves the decoding. It doesn't always save the download:

* On Go 1.27, closing an unread body makes `net/http` read up to 256 KiB to reuse the connection.
  On Go 1.26, it closes the connection.
* `client.KeepAliveTransport`, installed by `Runtime.EnableConnectionReuse`, reads the whole body.
* `Runtime.Debug` reads the whole body to dump it.

## Tracing

`WithOpenTelemetry` does not mark a span as failed when the request ends with a `304`:
declared in the spec, returned as `*runtime.APIError`, or replaced by `client.ErrNotModified`.
The span keeps its `http.response.status_code` attribute.

## Full caching

For a cache that stores responses and applies `Cache-Control` and the other rules of
[RFC 9111][rfc9111], set a caching `http.RoundTripper` as `Runtime.Transport`. With
`client.NewWithClient`, set it on the `http.Client` instead. Such a transport turns a `304`
into the stored `200`, so the client decodes the body every time.

[rfc9110-cond]: https://www.rfc-editor.org/rfc/rfc9110#section-13
[rfc9110-weak]: https://www.rfc-editor.org/rfc/rfc9110#section-8.8.3.2
[rfc9111]: https://www.rfc-editor.org/rfc/rfc9111
[etag-match]: https://pkg.go.dev/github.com/go-openapi/runtime/server-middleware/etag#Match
[with-revalidation]: https://pkg.go.dev/github.com/go-openapi/runtime/client#WithRevalidation
[err-not-modified]: https://pkg.go.dev/github.com/go-openapi/runtime/client#ErrNotModified
