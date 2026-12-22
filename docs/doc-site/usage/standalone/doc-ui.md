---
title: Doc UIs & spec serving
weight: 30
description: |
  Stdlib-only Swagger UI, RapiDoc, Redoc and spec-serving handlers
  from the docui package.
---

[`server-middleware/docui`](https://pkg.go.dev/github.com/go-openapi/runtime/server-middleware/docui)
ships ready-to-mount `http.Handler`s that serve the three popular
OpenAPI documentation UIs and the spec document itself. Standard
library only — no template engine, no asset bundler, no transitive
OpenAPI dependency.

## Two equivalent patterns

Each UI is exposed in two shapes; pick whichever fits your wiring style.

### Direct handler wrap — `SwaggerUI(next, opts...)`

For when you already have an `http.Handler` you want to decorate.

{{< code file="standalone/docui/main.go" lang="go" region="directWrap" >}}

Requests under the configured doc path render the UI; everything else
falls through to `next`.

### Middleware factory — `UseSwaggerUI(opts...)`

For composition with other middlewares (`alice.New(...)`, your own
chain, etc.):

{{< code file="standalone/docui/main.go" lang="go" region="middlewareFactory" >}}

`Use*` returns a `func(http.Handler) http.Handler` — the standard
go-style middleware adapter.

## Available UIs

| UI                      | Direct                    | Middleware factory          |
|-------------------------|---------------------------|-----------------------------|
| Swagger UI              | `docui.SwaggerUI`         | `docui.UseSwaggerUI`        |
| Swagger UI OAuth2 cb    | `docui.SwaggerUIOAuth2Callback` | `docui.UseSwaggerUIOAuth2Callback` |
| RapiDoc                 | `docui.RapiDoc`           | `docui.UseRapiDoc`          |
| Redoc                   | `docui.Redoc`             | `docui.UseRedoc`            |

The OAuth2 callback handler is the small static page Swagger UI redirects
to after an OAuth2 authorization — mount it at the path you configure in
your OAuth provider.

## Common options

| Option                        | Purpose                                                                                  | Default                                                                                                                                                                                                              |
|-------------------------------|------------------------------------------------------------------------------------------|----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `WithUIBasePath(string)`      | Base path the UI is served from. Slash is prepended if missing.                          | `/`                                                                                                                                                                                                                  |
| `WithUIPath(string)`          | Sub-path under the base path (final URL: `{base}/{path}`).                               | `docs`                                                                                                                                                                                                               |
| `WithUITitle(string)`         | HTML `<title>` of the rendered page.                                                     | `API Documentation`                                                                                                                                                                                                  |
| `WithUIAssetsURL(string)`     | URL of the JS bundle for the UI.                                                         | Redoc → `https://cdn.jsdelivr.net/npm/redoc@3/bundles/redoc.standalone.js`<br/>RapiDoc → `https://unpkg.com/rapidoc/dist/rapidoc-min.js`<br/>Swagger UI → `https://unpkg.com/swagger-ui-dist/swagger-ui-bundle.js`     |
| `WithUITemplate(tpl)`         | Replace the bundled HTML template entirely (`~string` or `~[]byte`).                     | bundled minimal template                                                                                                                                                                                             |
| `WithSpecURL(string)`         | URL the UI fetches the spec from.                                                        | `/swagger.json`                                                                                                                                                                                                      |
| `WithSpecURLs(specs...)`      | Several specs, with a selector in the page (see [below](#several-specs)).                | none                                                                                                                                                                                                                 |
| `WithSwaggerUIOptions(opts)`  | Swagger UI only: asset URLs, favicons, OAuth2 callback URL, validator (see below).       | zero value                                                                                                                                                                                                           |
| `WithRedocOptions(opts)`      | Redoc only: telemetry (see [below](#redoc-options--docuiredocoptions)).                  | zero value                                                                                                                                                                                                           |

`WithUITemplate` panics at request time if the supplied template fails
to parse or execute — fail loud, not silent. Reference docs for the
templates each UI accepts:

- Redoc: <https://github.com/Redocly/redoc/blob/main/docs/deployment/html.md>
- RapiDoc: <https://github.com/rapi-doc/RapiDoc>
- Swagger UI: <https://github.com/swagger-api/swagger-ui>

### Several specs

`WithSpecURLs` lists several documents, and adds a selector to the page.
Serve each document at its URL:

{{< code file="standalone/docui/main.go" lang="go" region="severalSpecs" >}}

The page opens the first document. To link to another one, pass its name
in the query: `/docs?urls.primaryName=Orders`. The same link works with
all the UIs.

- Swagger UI shows the selector in its top bar.
- Redoc and RapiDoc have no selector. Their default template adds a bar at
  the top of the page, with a small inline script. If your
  `Content-Security-Policy` forbids inline scripts, the selector does not
  work.
- Names must be unique: `docui` adds a number to the duplicates, such as
  `Pets (2)`. An empty name defaults to the URL.
- With a single document, the page has no selector, as with `WithSpecURL`.
- In your own template (`WithUITemplate`), range over `.SpecURLs`, which
  has the fields `.Name` and `.URL`.

### Swagger UI options — `docui.SwaggerUIOptions`

`WithSwaggerUIOptions` takes a `docui.SwaggerUIOptions` struct. Redoc
and RapiDoc ignore it. An empty field keeps its default.

| Field               | Purpose                                                    | Default                                                       |
|---------------------|------------------------------------------------------------|---------------------------------------------------------------|
| `SwaggerPresetURL`  | URL of the standalone preset script.                       | `https://unpkg.com/swagger-ui-dist/swagger-ui-standalone-preset.js` |
| `SwaggerStylesURL`  | URL of the style sheet.                                    | `https://unpkg.com/swagger-ui-dist/swagger-ui.css`            |
| `Favicon16`         | URL of the 16x16 favicon.                                  | `https://unpkg.com/swagger-ui-dist/favicon-16x16.png`         |
| `Favicon32`         | URL of the 32x32 favicon.                                  | `https://unpkg.com/swagger-ui-dist/favicon-32x32.png`         |
| `OAuth2CallbackURL` | `oauth2RedirectUrl` passed to Swagger UI.                  | `{base}/{path}/oauth2-callback`                               |
| `SpecValidator`     | Shows the badge of `validator.swagger.io`.                 | `false`                                                       |

Set both favicons. If either `Favicon16` or `Favicon32` is empty, the
page uses both defaults:

```go
mw := docui.UseSwaggerUI(
    docui.WithSwaggerUIOptions(docui.SwaggerUIOptions{
        Favicon16: "/static/favicon-16x16.png",
        Favicon32: "/static/favicon-32x32.png",
    }),
)
```

The page links the icons; serve the image files yourself, or use
absolute URLs. Redoc and RapiDoc have no favicon option: give them
your own page with `WithUITemplate`.

### Redoc options — `docui.RedocOptions`

`WithRedocOptions` takes a `docui.RedocOptions` struct. The other UIs
ignore it.

| Field       | Purpose                                          | Default |
|-------------|--------------------------------------------------|---------|
| `Telemetry` | Lets Redoc v3 send usage data to Redocly.        | `false` |

### Calls to third parties

By default, the pages only load their assets: the UI, its fonts and its
images. Two options add calls to another site:

| Option                           | Site                       | Data sent                                            |
|----------------------------------|----------------------------|------------------------------------------------------|
| `RedocOptions.Telemetry`         | `otel.cloud.redocly.com`   | [usage data](https://redocly.com/docs/redoc/v3.x/telemetry), without the content of the spec |
| `SwaggerUIOptions.SpecValidator` | `validator.swagger.io`     | the URL of the spec, unless it is on localhost        |

Up to v0.35.1, both were on. To get them back:

```go
docui.WithRedocOptions(docui.RedocOptions{Telemetry: true})
docui.WithSwaggerUIOptions(docui.SwaggerUIOptions{SpecValidator: true})
```

A template set by `WithUITemplate` makes its own choice: set
`disable-telemetry="true"` on the `<redoc>` tag, or `validatorUrl: null`
in the Swagger UI configuration.

### Redoc v2

`docui.Redoc` loads Redoc v3, which ships as an ES module: the default
template uses `<script type="module">`. The Redoc v2 bundle does not load
as a module. If you pin a Redoc v2 bundle with `WithUIAssetsURL`, add
`WithRedocV2()`: it switches to a classic `<script>` template and, if you
set no URL, to `https://cdn.jsdelivr.net/npm/redoc@2/bundles/redoc.standalone.js`.

## Serving the spec document — `ServeSpec` / `UseSpec`

The UIs only render — they do not host the spec document themselves.
Use the `Spec` helpers for that:

{{< code file="standalone/docui/main.go" lang="go" region="serveSpec" >}}

or as middleware:

{{< code file="standalone/docui/main.go" lang="go" region="useSpec" >}}

If you want the spec path the UIs use to stay in sync with the path
the spec is served from:

{{< code file="standalone/docui/main.go" lang="go" region="pathFromOptions" >}}

## Replacing the docs page of a go-swagger server

A go-swagger generated server serves its doc UI through
`Context.APIHandler` (Redoc) or `Context.APIHandlerSwaggerUI` (Swagger
UI, with `api.UseSwaggerUI()`), with default options. Neither takes
options from your code. To change the page, serve your own at the same
path in `setupGlobalMiddleware` of `configure_{name}.go`. It wraps the
generated handler, so your page answers first:

```go
import "github.com/go-openapi/runtime/server-middleware/docui"

func setupGlobalMiddleware(handler http.Handler) http.Handler {
    swaggerUI := docui.UseSwaggerUI(
        docui.WithUIBasePath("/api"), // the basePath of your spec
        docui.WithUITitle("My API"),
        docui.WithSwaggerUIOptions(docui.SwaggerUIOptions{
            Favicon16: "/static/favicon-16x16.png",
            Favicon32: "/static/favicon-32x32.png",
        }),
    )

    return swaggerUI(handler)
}
```

The page answers at `/api/docs` and loads the spec from
`/swagger.json`, which the generated handler still serves.

## Putting it together

A complete net/http server with no OpenAPI runtime in the picture:

{{< code file="standalone/docui/main.go" lang="go" region="puttingItTogether" >}}

Visit:

- `http://localhost:8080/docs` — Swagger UI
- `http://localhost:8080/openapi.yaml` — the spec document
- `http://localhost:8080/v1/ping` — the application
