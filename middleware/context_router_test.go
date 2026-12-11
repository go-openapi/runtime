// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package middleware

import (
	stdcontext "context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/go-openapi/runtime/internal/testing/petstore"
	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"
)

// fakeRouter is a Router that knows nothing: it lets a test check that the Context keeps a router passed to it.
type fakeRouter struct{}

func (fakeRouter) Lookup(_, _ string) (*MatchedRoute, bool) { return nil, false }
func (fakeRouter) OtherMethods(_, _ string) []string        { return []string{"FAKE"} }

func TestContextNilRouter(t *testing.T) {
	t.Parallel()

	newRequest := func(t *testing.T, method, target string) *http.Request {
		t.Helper()

		request, err := http.NewRequestWithContext(stdcontext.Background(), method, target, nil)
		require.NoError(t, err)

		return request
	}

	t.Run("should route with a fresh untyped context", func(t *testing.T) {
		t.Parallel()

		spec, api := petstore.NewAPI(t)
		ctx := NewContext(spec, api, nil)

		matched, _, ok := ctx.RouteInfo(newRequest(t, http.MethodGet, "/api/pets"))
		require.TrueT(t, ok)
		assert.EqualT(t, "/api/pets", matched.PathPattern)
		assert.ElementsMatch(t, []string{http.MethodGet, http.MethodPost}, ctx.AllowedMethods(newRequest(t, http.MethodPut, "/api/pets")))
	})

	t.Run("should route with a fresh routable context", func(t *testing.T) {
		t.Parallel()

		spec, api := petstore.NewAPI(t)
		routable := NewContext(spec, api, nil).api
		ctx := NewRoutableContext(spec, routable, nil)

		_, ok := ctx.LookupRoute(newRequest(t, http.MethodGet, "/api/pets/1"))
		assert.TrueT(t, ok)
	})

	t.Run("should keep the router passed to the context", func(t *testing.T) {
		t.Parallel()

		spec, api := petstore.NewAPI(t)
		ctx := NewContext(spec, api, fakeRouter{})

		_, ok := ctx.LookupRoute(newRequest(t, http.MethodGet, "/api/pets"))
		assert.FalseT(t, ok)
		assert.Equal(t, []string{"FAKE"}, ctx.AllowedMethods(newRequest(t, http.MethodGet, "/api/pets")))

		rec := httptest.NewRecorder()
		ctx.RoutesHandler(nil).ServeHTTP(rec, newRequest(t, http.MethodGet, "/api/pets"))
		assert.EqualT(t, http.StatusMethodNotAllowed, rec.Code)
	})

	t.Run("should build the router once under concurrent first use", func(t *testing.T) {
		t.Parallel()

		spec, api := petstore.NewAPI(t)
		ctx := NewContext(spec, api, nil)

		const workers = 8
		var wg sync.WaitGroup
		for i := range workers {
			wg.Go(func() {
				if i%2 == 0 {
					_ = ctx.RoutesHandler(nil)

					return
				}
				_, _ = ctx.LookupRoute(newRequest(t, http.MethodGet, "/api/pets"))
			})
		}
		wg.Wait()

		first := ctx.getRouter()
		assert.Same(t, first, ctx.getRouter())
	})
}
