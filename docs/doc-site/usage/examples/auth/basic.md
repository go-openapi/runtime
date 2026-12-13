---
title: HTTP Basic
weight: 20
description: |
  RFC 7617 Basic auth with realm and a WWW-Authenticate challenge on
  failure.
---

Same shape as the [API key](../api-key/) example, but with
username:password decoded by the runtime and a realm advertised on
the failure response.

## Spec

```yaml
securityDefinitions:
  basicAuth:
    type: basic

security:
  - basicAuth: []
```

## Wiring

{{< code file="auth/basic/main.go" lang="go" region="registerBasicAuth" >}}

`BasicAuthRealmCtx` is the context-aware variant of `BasicAuthRealm`;
the non-`*Ctx` form
[`security.BasicAuthRealm("petstore", fn)`](https://pkg.go.dev/github.com/go-openapi/runtime/security#BasicAuthRealm)
takes a `func(user, pass string) (any, error)` instead.

## Replying with `WWW-Authenticate` on 401

The runtime adds the challenge to the 401 and 403 responses. You have
nothing to write.

A browser that gets a `Basic` challenge opens its login dialog, also for
a `fetch` call. If your web page has its own login form, remove the
header in a custom error handler. Here the page sends
`X-Requested-With: XMLHttpRequest` with its calls:

{{< code file="auth/basic/main.go" lang="go" region="removeBasicChallenge" >}}

## Exercise

```sh
# Valid credentials
curl -i -u alice:s3cret http://127.0.0.1:8080/pets

# Missing or wrong credentials → 401 with challenge
curl -i http://127.0.0.1:8080/pets
# HTTP/1.1 401 Unauthorized
# WWW-Authenticate: Basic realm="petstore"
```

## When to combine with other schemes

Basic + Bearer is a common "either credential works" requirement.
That's the AND/OR composition case — see
[composed](../composed/) for how to declare and wire it.
