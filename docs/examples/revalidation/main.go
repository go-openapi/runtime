// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

// Command revalidation backs the snippets on the doc-site "ETag revalidation" page.
// Each region between snippet markers is the source of a {{< code region="..." >}} include.
//
// It runs a product API in process, with three clients:
//
//   - a client that sends If-None-Match as a parameter declared in the spec;
//   - a client that uses [client.WithRevalidation], for a spec that declares neither the header nor the 304;
//   - a client with a custom option, for a server that ignores If-None-Match and sends unquoted ETags.
//
// Each client calls the API three times: the product is new, then unchanged, then changed.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	oaerrors "github.com/go-openapi/errors"
	"github.com/go-openapi/loads"
	"github.com/go-openapi/runtime"
	"github.com/go-openapi/runtime/client"
	"github.com/go-openapi/runtime/middleware"
	"github.com/go-openapi/runtime/middleware/untyped"
	"github.com/go-openapi/runtime/server-middleware/etag"
	"github.com/go-openapi/strfmt"
)

// snippet:spec
const specJSON = `{
  "swagger": "2.0",
  "info": {"title": "Products", "version": "1.0.0"},
  "produces": ["application/json"],
  "paths": {
    "/products/{id}": {
      "get": {
        "operationId": "getProduct",
        "parameters": [
          {"name": "id", "in": "path", "type": "string", "required": true},
          {"name": "If-None-Match", "in": "header", "type": "string"}
        ],
        "responses": {
          "200": {
            "description": "The product",
            "schema": {"$ref": "#/definitions/Product"},
            "headers": {"ETag": {"type": "string"}}
          },
          "304": {
            "description": "The product has not changed",
            "headers": {"ETag": {"type": "string"}}
          },
          "404": {"description": "No such product"}
        }
      }
    },
    "/legacy/products/{id}": {
      "get": {
        "operationId": "getLegacyProduct",
        "parameters": [
          {"name": "id", "in": "path", "type": "string", "required": true}
        ],
        "responses": {
          "200": {
            "description": "The product, always with a body",
            "schema": {"$ref": "#/definitions/Product"},
            "headers": {"ETag": {"type": "string"}}
          }
        }
      }
    }
  },
  "definitions": {
    "Product": {
      "type": "object",
      "properties": {
        "id": {"type": "string"},
        "name": {"type": "string"},
        "price": {"type": "number"}
      }
    }
  }
}`

// endsnippet:spec

const (
	initialPrice = 30
	newPrice     = 35
	changeStep   = 2 // the product changes before the third call
)

// Product is the resource served by the API.
type Product struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	Price float64 `json:"price"`
}

// --- Server -----------------------------------------------------------

// catalog holds the products and a version number for each.
type catalog struct {
	mu       sync.Mutex
	products map[string]Product
	versions map[string]int
}

func newCatalog() *catalog {
	return &catalog{
		products: map[string]Product{"p1": {ID: "p1", Name: "Kettle", Price: initialPrice}},
		versions: map[string]int{"p1": 1},
	}
}

func (c *catalog) get(id string) (Product, int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	p, ok := c.products[id]

	return p, c.versions[id], ok
}

// setPrice changes a product and its version.
func (c *catalog) setPrice(id string, price float64) {
	c.mu.Lock()
	defer c.mu.Unlock()

	p := c.products[id]
	p.Price = price
	c.products[id] = p
	c.versions[id]++
}

// snippet:serverHandler
// getProduct answers 304 when the If-None-Match header matches the current ETag of the product.
//
// The ETag derives from a version number that changes with the product, so the handler never hashes the body.
func (c *catalog) getProduct(params any) (any, error) {
	values, _ := params.(map[string]any)
	id, _ := values["id"].(string)
	ifNoneMatch, _ := values["If-None-Match"].(string)

	product, version, ok := c.get(id)
	if !ok {
		return nil, oaerrors.NotFound("no product %q", id)
	}

	current := fmt.Sprintf(`"v%d"`, version) // the quotes are part of the ETag

	return middleware.ResponderFunc(func(w http.ResponseWriter, producer runtime.Producer) {
		w.Header().Set("ETag", current)

		if etag.Match(ifNoneMatch, current) {
			w.WriteHeader(http.StatusNotModified)

			return
		}

		w.WriteHeader(http.StatusOK)
		_ = producer.Produce(w, product)
	}), nil
}

// endsnippet:serverHandler

// getLegacyProduct always sends the body, with an ETag that lacks the quotes required by RFC 9110.
func (c *catalog) getLegacyProduct(params any) (any, error) {
	values, _ := params.(map[string]any)
	id, _ := values["id"].(string)

	product, version, _ := c.get(id)

	return middleware.ResponderFunc(func(w http.ResponseWriter, producer runtime.Producer) {
		w.Header().Set("ETag", fmt.Sprintf("v%d", version))
		w.WriteHeader(http.StatusOK)
		_ = producer.Produce(w, product)
	}), nil
}

func newServer(c *catalog) (*httptest.Server, error) {
	doc, err := loads.Analyzed(json.RawMessage(specJSON), "")
	if err != nil {
		return nil, err
	}

	api := untyped.NewAPI(doc).WithJSONDefaults()
	api.RegisterOperation(http.MethodGet, "/products/{id}", runtime.OperationHandlerFunc(c.getProduct))
	api.RegisterOperation(http.MethodGet, "/legacy/products/{id}", runtime.OperationHandlerFunc(c.getLegacyProduct))

	return httptest.NewServer(middleware.Serve(doc, api)), nil
}

// --- Client store -----------------------------------------------------

// snippet:clientStore
// entry keeps a product with the validators of the response it came from.
type entry struct {
	product Product
	rv      client.Revalidators
}

// store holds the products known to the client, keyed by URL.
// Include in the key everything that changes the response: parameters, Accept, user identity.
type store struct {
	mu      sync.Mutex
	entries map[string]entry
}

func (s *store) get(key string) entry {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.entries[key]
}

func (s *store) put(key string, e entry) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.entries[key] = e
}

// endsnippet:clientStore

// --- Clients ----------------------------------------------------------

// errProductNotModified plays the role of the error type that go-swagger generates for the declared 304 response.
var errProductNotModified = errors.New("product not modified")

// readProduct decodes a 200 response, like the reader of a generated client.
func readProduct(resp runtime.ClientResponse, consumer runtime.Consumer) (any, error) {
	switch resp.Code() {
	case http.StatusOK:
		var p Product
		if err := consumer.Consume(resp.Body(), &p); err != nil {
			return nil, err
		}

		return &p, nil
	case http.StatusNotModified:
		return nil, errProductNotModified
	default:
		return nil, runtime.NewAPIError("getProduct", nil, resp.Code())
	}
}

func productOperation(path, id string, params runtime.ClientRequestWriterFunc) *runtime.ClientOperation {
	return &runtime.ClientOperation{
		ID:          "getProduct",
		Method:      http.MethodGet,
		PathPattern: path,
		Schemes:     []string{"http"},
		Params: runtime.ClientRequestWriterFunc(func(req runtime.ClientRequest, reg strfmt.Registry) error {
			if err := req.SetPathParam("id", id); err != nil {
				return err
			}
			if params != nil {
				return params(req, reg)
			}

			return nil
		}),
		Reader: runtime.ClientResponseReaderFunc(readProduct),
	}
}

// snippet:declaredClient
// getDeclared uses the If-None-Match parameter and the 304 response declared in the spec.
//
// With a generated client, this is:
//
//	params := products.NewGetProductParams().WithID(id).WithIfNoneMatch(&cached.rv.ETag)
//	res, err := api.Products.GetProduct(params)
//	var notModified *products.GetProductNotModified
//	if errors.As(err, &notModified) { ... }
func getDeclared(ctx context.Context, rt *client.Runtime, s *store, id string) (Product, error) {
	key := "/products/" + id
	cached := s.get(key)

	op := productOperation("/products/{id}", id, func(req runtime.ClientRequest, _ strfmt.Registry) error {
		if cached.rv.ETag == "" {
			return nil
		}

		return req.SetHeaderParam("If-None-Match", cached.rv.ETag)
	})

	// A generated client reads the ETag into a field of the response.
	var received string
	reader := op.Reader
	op.Reader = runtime.ClientResponseReaderFunc(func(resp runtime.ClientResponse, cons runtime.Consumer) (any, error) {
		received = resp.GetHeader("ETag")

		return reader.ReadResponse(resp, cons)
	})

	result, err := rt.SubmitContext(ctx, op)
	switch {
	case errors.Is(err, errProductNotModified):
		return cached.product, nil
	case err != nil:
		return Product{}, err
	}

	product, ok := result.(*Product)
	if !ok {
		return Product{}, fmt.Errorf("unexpected result %T", result)
	}
	s.put(key, entry{product: *product, rv: client.Revalidators{ETag: received}})

	return *product, nil
}

// endsnippet:declaredClient

// snippet:optionClient
// getWithOption uses [client.WithRevalidation], for a spec that declares neither If-None-Match nor 304.
//
// With a generated client, pass the option to the operation:
//
//	res, err := api.Products.GetProduct(params, client.WithRevalidation(&rv))
func getWithOption(ctx context.Context, rt *client.Runtime, s *store, id string) (Product, error) {
	key := "/products/" + id
	cached := s.get(key)
	rv := cached.rv // a copy: concurrent calls must not share it

	op := productOperation("/products/{id}", id, nil)
	client.WithRevalidation(&rv)(op)

	result, err := rt.SubmitContext(ctx, op)
	switch {
	case errors.Is(err, client.ErrNotModified):
		return cached.product, nil
	case err != nil:
		return Product{}, err
	}

	product, ok := result.(*Product)
	if !ok {
		return Product{}, fmt.Errorf("unexpected result %T", result)
	}
	s.put(key, entry{product: *product, rv: rv})

	return *product, nil
}

// endsnippet:optionClient

// snippet:customOption
// skipKnownETag skips the reader of a 200 response when known returns true for its ETag.
//
// Use such an option with a server that always sends the body.
// It returns [client.ErrNotModified], so tracing does not mark the span as failed.
func skipKnownETag(known func(etag string) bool) func(*runtime.ClientOperation) {
	return func(op *runtime.ClientOperation) {
		next := op.Reader
		op.Reader = runtime.ClientResponseReaderFunc(func(resp runtime.ClientResponse, cons runtime.Consumer) (any, error) {
			if resp.Code() == http.StatusOK && known(resp.GetHeader("ETag")) {
				return nil, client.ErrNotModified // the body is not decoded
			}

			return next.ReadResponse(resp, cons)
		})
	}
}

// endsnippet:customOption

// getLegacy uses skipKnownETag with a server that ignores If-None-Match.
func getLegacy(ctx context.Context, rt *client.Runtime, s *store, id string) (Product, error) {
	key := "/legacy/products/" + id
	cached := s.get(key)

	var received string
	op := productOperation("/legacy/products/{id}", id, nil)
	skipKnownETag(func(tag string) bool {
		received = tag

		return tag != "" && tag == cached.rv.ETag
	})(op)

	result, err := rt.SubmitContext(ctx, op)
	switch {
	case errors.Is(err, client.ErrNotModified):
		return cached.product, nil
	case err != nil:
		return Product{}, err
	}

	product, ok := result.(*Product)
	if !ok {
		return Product{}, fmt.Errorf("unexpected result %T", result)
	}
	s.put(key, entry{product: *product, rv: client.Revalidators{ETag: received}})

	return *product, nil
}

// --- Scenario ---------------------------------------------------------

type getFunc func(context.Context, *client.Runtime, *store, string) (Product, error)

// scenario calls get three times: on a new product, an unchanged one, and a changed one.
// It returns the status codes sent by the server and the prices returned to the caller.
func scenario(ctx context.Context, get getFunc) (statuses []int, prices []float64, err error) {
	c := newCatalog()
	server, err := newServer(c)
	if err != nil {
		return nil, nil, err
	}
	defer server.Close()

	rt := client.New(strings.TrimPrefix(server.URL, "http://"), "/", []string{"http"})
	recorder := &statusRecorder{next: http.DefaultTransport}
	rt.Transport = recorder

	s := &store{entries: make(map[string]entry)}
	for step := range 3 {
		if step == changeStep {
			c.setPrice("p1", newPrice)
		}

		p, err := get(ctx, rt, s, "p1")
		if err != nil {
			return nil, nil, err
		}

		prices = append(prices, p.Price)
	}

	return recorder.statuses, prices, nil
}

// statusRecorder records the status code of each response.
type statusRecorder struct {
	next     http.RoundTripper
	statuses []int
}

func (r *statusRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.next.RoundTrip(req)
	if err == nil {
		r.statuses = append(r.statuses, resp.StatusCode)
	}

	return resp, err
}

func main() {
	for _, c := range []struct {
		name string
		get  getFunc
	}{
		{"declared in the spec", getDeclared},
		{"WithRevalidation", getWithOption},
		{"custom option", getLegacy},
	} {
		statuses, prices, err := scenario(context.Background(), c.get)
		if err != nil {
			log.Fatalf("%s: %v", c.name, err)
		}

		log.Printf("%-21s statuses %v, prices %v\n", c.name, statuses, prices)
	}
}
