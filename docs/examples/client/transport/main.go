// SPDX-License-Identifier: Apache-2.0

// Command transport backs the snippets on the doc-site
// "Transport" page. Each function below is the source of a
// `{{< code region="..." >}}` include; the package as a whole compiles
// and lints so the snippets cannot rot silently.
//
// `go run .` exercises the non-blocking demos (construction and wiring).
// No outbound HTTP calls are issued.
package main

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/url"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/runtime/client"
	"github.com/go-openapi/strfmt"
)

// --- Stubs (excluded from rendered snippets) ------------------------

// host, base, schemes stand in for the values a generated client would
// pass to client.NewWithClient. They are referenced from snippets that
// would otherwise need full literals on every line.
var (
	host    = "api.example.com"
	base    = "/v1"
	schemes = []string{"https"}
)

// use silences "declared and not used" diagnostics for snippet-local
// values that exist only to make the demo compile.
func use(_ ...any) {}

func main() {
	registerVendorCodec()
	if _, err := setupMutualTLS(); err != nil {
		log.Printf("TLS setup (expected to fail without certs): %v", err)
	}
	timeoutClient()
	proxyExplicit()
	enableConnectionReuse()
	inProcess()
}

// --- Snippets -------------------------------------------------------

func registerVendorCodec() {
	// snippet:registerVendorCodec
	rt := client.New("api.example.com", "/v1", []string{"https"})
	rt.Consumers["application/vnd.acme.v1+json"] = runtime.JSONConsumer()
	rt.Producers["application/vnd.acme.v1+json"] = runtime.JSONProducer()
	// endsnippet:registerVendorCodec

	use(rt)
}

func setupMutualTLS() (*client.Runtime, error) {
	// snippet:setupMutualTLS
	httpClient, err := client.TLSClient(client.TLSClientOptions{
		Certificate: "/etc/ssl/client.pem",
		Key:         "/etc/ssl/client-key.pem",
		CA:          "/etc/ssl/ca.pem",
		ServerName:  "api.internal",
	})
	if err != nil {
		return nil, err
	}

	rt := client.NewWithClient("api.internal", "/v1", []string{"https"}, httpClient)
	// endsnippet:setupMutualTLS

	return rt, nil
}

func timeoutClient() {
	// snippet:timeoutClient
	httpClient := &http.Client{Timeout: client.DefaultTimeout}
	rt := client.NewWithClient(host, base, schemes, httpClient)
	// endsnippet:timeoutClient

	use(rt)
}

func proxyExplicit() {
	// snippet:proxyExplicit
	// Force a specific proxy. Cloning http.DefaultTransport keeps its timeouts.
	proxyURL, _ := url.Parse("http://proxy.internal:3128")
	//nolint:forcetypeassert // http.DefaultTransport is an *http.Transport unless the program replaced it
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(proxyURL)

	httpClient := &http.Client{Transport: tr}
	rt := client.NewWithClient(host, base, schemes, httpClient)
	// endsnippet:proxyExplicit

	use(rt)
}

func enableConnectionReuse() {
	// snippet:enableConnectionReuse
	rt := client.New("api.example.com", "/v1", []string{"https"})
	rt.EnableConnectionReuse()
	// endsnippet:enableConnectionReuse

	use(rt)
}

func inProcess() {
	// snippet:inProcess
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", runtime.JSONMime)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	rt := client.New("localhost", "/v1", []string{"http"})
	rt.Transport = client.InProcessTransport(handler)
	// endsnippet:inProcess

	res, err := rt.SubmitContext(context.Background(), &runtime.ClientOperation{
		ID:          "health",
		Method:      http.MethodGet,
		PathPattern: "/health",
		Params: runtime.ClientRequestWriterFunc(func(runtime.ClientRequest, strfmt.Registry) error {
			return nil
		}),
		Reader: runtime.ClientResponseReaderFunc(func(r runtime.ClientResponse, _ runtime.Consumer) (any, error) {
			return io.ReadAll(r.Body())
		}),
	})
	if err != nil {
		log.Printf("in-process call: %v", err)

		return
	}
	log.Printf("in-process call: %s", res)
}
