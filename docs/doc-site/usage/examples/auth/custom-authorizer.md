---
title: Custom Authorizer (RBAC)
weight: 60
description: |
  Pluggable Authorizer that gates the principal for the matched
  operation — a worked role-based access control example, orthogonal
  to whichever Authenticator was used.
---

Authentication answers *who*. Authorization answers *may they do
this?* — a separate decision the runtime asks of your `Authorizer`
**after** the principal has been resolved
([core / interfaces](../../../core/interfaces/#server-lifecycle--where-each-interface-fires)).

The runtime ships one trivial authorizer (`security.Authorized()` —
always-allow). Anything more interesting you write yourself.

## A role-based authorizer

{{< code file="auth/customauthorizer/main.go" lang="go" region="rbacAuthorizer" >}}

Two things worth knowing about the return value:

- A return implementing `errors.Error` is propagated as-is (status
  code preserved).
- Any other error is wrapped as `errors.New(403, err.Error())`.

That's why the example uses `errors.New(http.StatusForbidden, …)`
rather than `fmt.Errorf` — to keep control of the status code.

## Wire it

{{< code file="auth/customauthorizer/main.go" lang="go" region="wireAuthorizer" >}}

That's it — the runtime calls `Authorize` on every authenticated
request after the authenticator has populated the principal.

## Reading the principal & scopes elsewhere

Inside `Authorize`, use the `principal` argument:
`middleware.SecurityPrincipalFrom(r)` still returns `nil` there, because
`Context.Authorize` stores the principal on the request only after your
`Authorizer` accepts it. `middleware.MatchedRouteFrom(r)` works.

After that, code holding the authorized request reads the principal,
the scopes and the route:

{{< code file="auth/customauthorizer/main.go" lang="go" region="readPrincipal" >}}

That works in a go-swagger generated operation handler (on
`params.HTTPRequest`). In
[`middleware.Builder`](../../../server/pipeline/#composing-extra-middleware--builder)
middleware it depends on the API:

- go-swagger generated server: `nil` before `next.ServeHTTP`, the
  principal after it returns. The generated handler copies the
  authorized request into the one the `Builder` passed down.
- untyped API (`middleware.ServeWithBuilder`): `nil` before and after.
  The runtime passes a new request to the operation.

Middleware around the whole handler always reads `nil`. For audit
logging there, use the pointer-in-context recipe in the
[FAQ](../../../../tutorials/faq/#how-do-i-share-context-values-across-middlewares-when-using-an-external-router)
and fill the pointer from your `Authorizer`. Details:
[security / reading the principal back](../../../server/security/#reading-the-principal-back).

## Variations

- **OPA / Casbin / your own engine**: same shape — call out to the
  policy evaluator from inside the `AuthorizerFunc`.
- **Per-tenant check from a path parameter**: the router has matched
  the route and its path parameters before `Authorize` runs, so read
  them from `middleware.MatchedRouteFrom(r).Params`. With a principal
  type that records the user's tenant:

  ```go
  api.RegisterAuthorizer(runtime.AuthorizerFunc(func(r *http.Request, principal any) error {
      user, ok := principal.(*User)
      if !ok {
          return errors.New(http.StatusForbidden, "unexpected principal %T", principal)
      }

      tenant := middleware.MatchedRouteFrom(r).Params.Get("tenant_id")
      if tenant != user.Tenant {
          return errors.New(http.StatusForbidden, "user %s may not access tenant %q", user.Name, tenant)
      }

      return nil
  }))
  ```

  `Params` holds path parameters only, unescaped but not validated. Query, header and
  body parameters are not bound yet (see the last item).
- **Skip authorization for some routes**: combine the ACL with a
  short-circuit on the matched route (`route.Operation.ID`,
  `route.PathPattern`, etc.) before consulting the engine.
- **Per-method body inspection**: `Authorizer` runs after
  authentication but **before** parameter binding, so the request body
  has not been consumed at this point — for body-based decisions
  ("the document the user is editing must belong to them"), do the
  check inside the operation handler, where the bound params are
  available.
