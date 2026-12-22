// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package docui

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"
)

type uiHandler func(http.Handler, ...Option) http.Handler

func allUIs() map[string]uiHandler {
	return map[string]uiHandler{
		"swagger UI": SwaggerUI,
		"redoc":      Redoc,
		"redoc v2":   redocV2,
		"rapidoc":    RapiDoc,
	}
}

func redocV2(next http.Handler, opts ...Option) http.Handler {
	return Redoc(next, append([]Option{WithRedocV2()}, opts...)...)
}

func servePage(t *testing.T, ui uiHandler, opts ...Option) string {
	t.Helper()

	recorder := httptest.NewRecorder()
	ui(nil, opts...).ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/docs", nil))
	require.EqualT(t, http.StatusOK, recorder.Code)

	return recorder.Body.String()
}

func TestWithSpecURLs(t *testing.T) {
	specs := []NamedSpecURL{
		{Name: "Pets 1.0", URL: "/swagger.json"},
		{Name: "Orders 2.0", URL: "/specs/orders.json"},
	}

	for name, ui := range allUIs() {
		t.Run(name, func(t *testing.T) {
			t.Run("should not change the page for a single document", func(t *testing.T) {
				expected := servePage(t, ui, WithSpecURL("/pets.json"))

				assert.EqualT(t, expected, servePage(t, ui, WithSpecURLs(NamedSpecURL{Name: "Pets", URL: "/pets.json"})))
				assert.EqualT(t, expected, servePage(t, ui, WithSpecURL("/pets.json"), WithSpecURLs()))
				assert.StringNotContainsT(t, expected, "docui-")
				assert.StringNotContainsT(t, expected, "urls:")
			})

			t.Run("should support custom templates", func(t *testing.T) {
				const tpl = `<a href="{{ .SpecURL }}"></a>{{ range .SpecURLs }}<i>{{ .Name }}</i>{{ end }}`

				assert.EqualT(t,
					`<a href="/swagger.json"></a><i>Pets 1.0</i><i>Orders 2.0</i>`,
					servePage(t, ui, WithSpecURL("/ignored.json"), WithSpecURLs(specs...), WithUITemplate(tpl)),
				)
			})

			t.Run("should escape names and URLs", func(t *testing.T) {
				page := servePage(t, ui, WithSpecURLs(
					NamedSpecURL{Name: `</script><script>alert("name")</script>`, URL: "/a.json"},
					NamedSpecURL{Name: `"><img src=x onerror=alert(1)>`, URL: `/b.json"><script>alert("url")</script>`},
				))

				assert.StringNotContainsT(t, page, "<script>alert")
				assert.StringNotContainsT(t, page, "<img")
			})
		})
	}

	t.Run("swagger UI should use its native selector", func(t *testing.T) {
		page := servePage(t, SwaggerUI, WithSpecURLs(specs...))

		assert.StringContainsT(t, page,
			`urls: [{"name":"Pets 1.0","url":"/swagger.json"},{"name":"Orders 2.0","url":"/specs/orders.json"}],`)
		assert.StringNotContainsT(t, page, "docui-bar")
	})

	for _, name := range []string{"redoc", "redoc v2", "rapidoc"} {
		t.Run(name+" should have a selector", func(t *testing.T) {
			page := servePage(t, allUIs()[name], WithSpecURLs(specs...))

			assert.StringContainsT(t, page, `<option value="Pets 1.0" data-url="/swagger.json">Pets 1.0</option>`)
			assert.StringContainsT(t, page, `<option value="Orders 2.0" data-url="/specs/orders.json">Orders 2.0</option>`)
			assert.StringContainsT(t, page, `query.get('urls.primaryName')`)
		})
	}

	t.Run("should not retain the specs of the caller", func(t *testing.T) {
		mutable := []NamedSpecURL{{Name: "a", URL: "/a.json"}, {Name: "b", URL: "/b.json"}}
		opt := WithSpecURLs(mutable...)
		mutable[0].URL = "/changed.json"

		assert.StringNotContainsT(t, servePage(t, Redoc, opt), "changed")
	})

	t.Run("WithSpecPathFromOptions should use the first document", func(t *testing.T) {
		o := specOptionsWithDefaults([]SpecOption{WithSpecPathFromOptions(WithSpecURLs(
			NamedSpecURL{URL: "/first.json"}, NamedSpecURL{URL: "/second.json"},
		))})

		assert.EqualT(t, "/first.json", o.Path)
	})
}

func TestUniqueNames(t *testing.T) {
	specs := []NamedSpecURL{
		{Name: "Pets", URL: "/1.json"},
		{Name: "Pets", URL: "/2.json"},
		{Name: "Pets (2)", URL: "/3.json"},
		{Name: "Pets", URL: "/4.json"},
		{URL: "/5.json"},
	}

	assert.Equal(t, []NamedSpecURL{
		{Name: "Pets", URL: "/1.json"},
		{Name: "Pets (3)", URL: "/2.json"},
		{Name: "Pets (2)", URL: "/3.json"},
		{Name: "Pets (4)", URL: "/4.json"},
		{Name: "/5.json", URL: "/5.json"},
	}, uniqueNames(specs))
	assert.EqualT(t, "Pets", specs[1].Name) // the input does not change
}
