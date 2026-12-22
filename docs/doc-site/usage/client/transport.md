---
title: Transport
weight: 10
description: |
  Configuring client.Runtime — TLS, timeouts, proxy, keepalive,
  the underlying http.Client and in-process calls.
---

[`client.Runtime`](https://pkg.go.dev/github.com/go-openapi/runtime/client#Runtime)
wraps a `*http.Client` plus the wire-format codecs needed to call an
OpenAPI-described API. This page covers the knobs that shape the
underlying HTTP behaviour; auth, tracing and request submission live
on their own pages.

## Constructors

```go
func New(host, basePath string, schemes []string) *Runtime
func NewWithClient(host, basePath string, schemes []string, client *http.Client) *Runtime
```

See [`client.New`](https://pkg.go.dev/github.com/go-openapi/runtime/client#New)
and [`client.NewWithClient`](https://pkg.go.dev/github.com/go-openapi/runtime/client#NewWithClient)
for the authoritative signatures.

`New` builds a runtime against `http.DefaultTransport`. `NewWithClient`
takes an explicit `*http.Client` — use it when you need a non-default
transport (custom TLS, a proxy, an instrumented round-tripper, etc.)
or want to share a client across runtimes.

`schemes` lists allowed URL schemes (`"https"`, `"http"`); the runtime
picks one when building a request, preferring HTTPS.

`New` does not build the `*http.Client` right away. On the first
submit, `Runtime` builds it once from `rt.Transport` and `rt.Jar`.
Set `rt.Transport` before the first call: later changes are ignored.
`NewWithClient` uses your client as it is and ignores `rt.Transport`;
configure the `Transport` of that `*http.Client` instead.

## What `New` sets up for you

| Field                      | Default                                                                                   |
|----------------------------|-------------------------------------------------------------------------------------------|
| `DefaultMediaType`         | `application/json` (`runtime.JSONMime`)                                                   |
| `Consumers` / `Producers`  | JSON, XML, YAML, plain text, HTML, CSV and `application/octet-stream` byte stream codecs. |
| `Transport`                | `http.DefaultTransport`                                                                   |
| `Context`                  | `context.Background()` (legacy field — see [requests](../requests/))                      |
| `Debug`                    | enabled if `SWAGGER_DEBUG` or `DEBUG` env var is set                                      |

You can replace any of these after construction. Example: register a
custom codec for a vendor JSON content type that the client will
encounter on responses.

{{< code file="client/transport/main.go" lang="go" region="registerVendorCodec" >}}

## Custom `RoundTripper` — headers on every request

To add a header to every request (`User-Agent`, a request id, a
signature), wrap the transport in your own `http.RoundTripper`:

```go
// headerTransport adds a header to every request.
type headerTransport struct {
	next http.RoundTripper
}

func (t headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context()) // a RoundTripper must not modify its input
	req.Header.Set("User-Agent", "my-tool/1.0")
	return t.next.RoundTrip(req)
}

rt := client.New(host, basePath, schemes)
rt.Transport = headerTransport{next: rt.Transport}
```

Set `rt.Transport` before the first call. With `NewWithClient`, set the
`Transport` field of your `*http.Client` instead: the runtime ignores
`rt.Transport` then.

`RoundTrip` gets the final request, after the auth writers ran, so it
can also sign the request. The request carries the context of the
call: a tracer other than OpenTelemetry can inject its propagation
headers here.

Without a round tripper, a `runtime.ClientAuthInfoWriterFunc` on
`rt.DefaultAuthentication` can set headers too:

```go
rt.DefaultAuthentication = runtime.ClientAuthInfoWriterFunc(func(r runtime.ClientRequest, _ strfmt.Registry) error {
	return r.SetHeaderParam("X-Request-Id", newRequestID())
})
```

The runtime calls `DefaultAuthentication` only for operations that
have no `AuthInfo` of their own, and skips it when the request already
has an `Authorization` header. It replaces any default credentials:
use `client.Compose(client.BearerToken(token), requestID)` to send both.

## TLS — `TLSClient` and `TLSClientOptions`

For mutual TLS, custom CAs or certificate pinning, set the TLS options
in `TLSClientOptions` and pass them to
[`TLSClient`](https://pkg.go.dev/github.com/go-openapi/runtime/client#TLSClient):

{{< code file="client/transport/main.go" lang="go" region="setupMutualTLS" >}}

Option highlights (the full struct is in the godoc):

| Group                | Fields                                                                                              |
|----------------------|-----------------------------------------------------------------------------------------------------|
| Client cert (paths)  | `Certificate`, `Key`, `KeyPassphrase` (for an encrypted key)                                        |
| Client cert (loaded) | `LoadedCertificate`, `LoadedKey`                                                                    |
| Server CAs           | `CA`, `LoadedCA`, `LoadedCAPool` (combined with each other; otherwise the system pool is used)      |
| Hostname / verify    | `ServerName`, `InsecureSkipVerify` (ignored when `ServerName` is set), `VerifyPeerCertificate`, `VerifyConnection` |
| Resumption           | `SessionTicketsDisabled`, `ClientSessionCache`                                                      |

`KeyPassphrase` decrypts a PKCS#8 key (`BEGIN ENCRYPTED PRIVATE KEY`) with
PBKDF2 (HMAC-SHA-256, SHA-384 or SHA-512) and AES-CBC, the default of
`openssl genrsa -aes256` in OpenSSL 3. Older encryptions return an error.
Convert the key:

```sh
openssl pkcs8 -topk8 -v2 aes-256-cbc -v2prf hmacWithSHA256 -in old.key -out new.key
```

For a key in memory, for example from a secret manager, use
[`security.X509KeyPair`](https://pkg.go.dev/github.com/go-openapi/runtime/security#X509KeyPair).
Servers can use it too, or `security.LoadX509KeyPair` for files.

`TLSClientAuth` always returns a config with `MinVersion = TLS 1.2`.

`TLSClient` returns an `*http.Client` for `NewWithClient`.
[`TLSTransport`](https://pkg.go.dev/github.com/go-openapi/runtime/client#TLSTransport)
returns its transport alone, to set as `rt.Transport` or to wrap. Both
build the `*tls.Config` with
[`TLSClientAuth`](https://pkg.go.dev/github.com/go-openapi/runtime/client#TLSClientAuth),
and give the transport the settings of `http.DefaultTransport`: the
proxy from the environment, the dial, idle and TLS handshake timeouts,
and HTTP/2. Releases up to v0.33.5 returned a bare
`&http.Transport{TLSClientConfig: cfg}` instead, with no proxy and none
of these timeouts.

To use a config from `TLSClientAuth` with a transport of your own, set
it on a copy of the default transport:

```go
tr := http.DefaultTransport.(*http.Transport).Clone()
tr.TLSClientConfig = tlsCfg

rt := client.New("api.internal", "/v1", []string{"https"})
rt.Transport = tr
```

## Timeouts

Three settings bound a call:

1. **`DefaultTimeout`**: a package-level variable, `30 * time.Second`.
   The runtime sets it as the timeout of every request, before the
   params writer runs. Generated `NewXxxParams()` constructors copy it
   into the params too. Change it before you build params to change the
   default for the whole program: `client.DefaultTimeout = 5 * time.Second`.
2. **Per-request timeout**: the params writer calls `SetTimeout(d)` on
   the request, which replaces the default. Generated params do this
   with the value of `WithTimeout(d)`. A params struct built as a
   literal (`&XxxParams{}`) has a zero timeout, which means no timeout.
   The timeout becomes the deadline of the request `context.Context`
   derived inside `BuildHTTPContext` (see [requests](../requests/)). If
   the context you pass already has an earlier deadline, that one wins.
3. **HTTP client timeout**: set on the `*http.Client` you pass to
   `NewWithClient`. This is the standard `Client.Timeout` field; it
   applies regardless of the per-request value.

{{< code file="client/transport/main.go" lang="go" region="timeoutClient" >}}

## Proxy

Proxy configuration lives on the underlying `*http.Transport`, not on
`Runtime`. `client.New` uses `http.DefaultTransport`, which reads the
proxy from the environment with `http.ProxyFromEnvironment`:

- `HTTPS_PROXY` applies to `https://` URLs only, and `HTTP_PROXY` to
  `http://` URLs only. If your API uses `https`, setting `HTTP_PROXY`
  has no effect.
- Hosts listed in `NO_PROXY` go direct.
- Requests to `localhost` and loopback addresses never use the proxy.
- Go reads these variables once, on the first request. Set them before
  the process starts.

`TLSTransport` and `TLSClient` read the proxy from the environment too.

A transport you build from an `http.Transport` literal has no proxy
unless you set one, and has none of the other defaults either (see
[keep-alive](../../../tutorials/keep-alive/)). Clone
`http.DefaultTransport` instead, and change only what you need. To
force a specific proxy:

{{< code file="client/transport/main.go" lang="go" region="proxyExplicit" >}}

## Keepalive — `EnableConnectionReuse`

Some servers never close the response body, which prevents Go from
reusing the underlying TCP connection. `EnableConnectionReuse`
installs a transport middleware that drains the unread body on
`Close()` so the connection can return to the pool:

{{< code file="client/transport/main.go" lang="go" region="enableConnectionReuse" >}}

This is **not** enabled by default because for some servers the
response stream never completes and draining would block forever.
Turn it on when you've confirmed the server you're talking to does
the right thing.

## In-process calls — `InProcessTransport`

[`InProcessTransport`](https://pkg.go.dev/github.com/go-openapi/runtime/client#InProcessTransport)
serves each request with an `http.Handler` in the same process, with
no listener. Use it to test a server through its client, or to call an
API that the program serves itself with the same code as a remote call:

{{< code file="client/transport/main.go" lang="go" region="inProcess" >}}

With go-swagger, pass the handler of the generated API:
`client.InProcessTransport(api.Serve(nil))`.

The calls are still HTTP calls. The client encodes each request and
decodes each response, and the server binds and validates each request,
as over the network.

The handler runs in its own goroutine and writes the response body to a
pipe, so the client reads a streamed response while the handler writes
it. The handler's request carries the client's context. Closing the
response body cancels that context.

Limitations:

- `r.TLS` is nil: client certificate authentication fails. To test it,
  wrap the handler and set `r.TLS` before calling it.
- `r.RemoteAddr` is `127.0.0.1:0`.
- Trailers and `http.Hijacker` are not supported, and informational
  (1xx) responses are dropped.
- A panic in the handler returns an error to the client. net/http logs
  the panic and drops the connection instead.
- The settings of a network transport do nothing: TLS options, proxy,
  timeouts of the `*http.Transport`, and `rt.Trace`. The request
  timeout and the context deadline still apply.

## Debug logging

Two ways to enable wire-level dumps of requests and responses (both
go through `httputil.DumpRequest` / `DumpResponse`):

- Set the `SWAGGER_DEBUG` (or `DEBUG`) environment variable before the
  process starts. `client.New` picks this up.
- Call `rt.SetDebug(true)` at runtime.

`rt.SetLogger(myLogger)` swaps the destination away from the default
logger, which writes to `os.Stderr`.

The dump changes how connections are reused. `httputil.DumpResponse`
reads the whole response body into memory, so the connection goes back
to the idle pool when the body is closed. Without the dump, the JSON
decoder may stop before the end of the body, and Go closes the
connection instead. If connections are reused only when `DEBUG` is set,
call [`EnableConnectionReuse`](#keepalive--enableconnectionreuse). The
dump skips the body of `application/octet-stream` responses, and does
not read it.

`rt.Trace = true` logs the life of the connection instead of the bytes:
DNS, dial, TLS handshake, reuse of an idle connection, time to first
byte, and a summary line per request. It writes through the same
logger, with a `[trace] ` prefix. A line such as
`GotConn(reused=true, idle=true, idle-time=...)` shows a connection taken
from the idle pool. `Trace` does not read `SWAGGER_DEBUG` or `DEBUG`;
set it in code.

For most production debugging you'll get more value out of the
[OpenTelemetry tracing](../tracing/) than from raw dumps.
