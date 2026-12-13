// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/runtime/client"
	"github.com/go-openapi/runtime/client/internal/request"
)

const (
	headerCookie    = "Cookie"
	headerSetCookie = "Set-Cookie"
	sessionName     = "session"
	sessionValue    = "s3ss10n"
)

func TestCookies(t *testing.T) {
	t.Run("adds each cookie after the existing ones", func(t *testing.T) {
		r := request.New(http.MethodGet, "/", nil)
		require.NoError(t, r.SetHeaderParam(headerCookie, "theme=dark"))

		cookies, err := http.ParseCookie(sessionName + "=" + sessionValue + "; csrf=abc")
		require.NoError(t, err)

		w := Cookies(static(cookies))
		require.NoError(t, request.Authenticate(t.Context(), w, r, nil))

		assert.EqualT(t, "theme=dark; session=s3ss10n; csrf=abc", r.GetHeaderParams().Get(headerCookie))
	})

	t.Run("an empty list fails", func(t *testing.T) {
		r := request.New(http.MethodGet, "/", nil)
		err := request.Authenticate(t.Context(), Cookies(static([]*http.Cookie(nil))), r, nil)
		require.ErrorIs(t, err, errNoCookie)
	})

	t.Run("an invalid cookie fails", func(t *testing.T) {
		r := request.New(http.MethodGet, "/", nil)
		bad := []*http.Cookie{{Name: "bad name", Value: "x"}} //nolint:gosec // G124 applies to Set-Cookie
		err := request.Authenticate(t.Context(), Cookies(static(bad)), r, nil)
		require.Error(t, err)
		assert.Empty(t, r.GetHeaderParams().Get(headerCookie))
	})
}

func TestKeepCookies(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	set := func(lines ...string) []*http.Cookie {
		h := http.Header{}
		for _, line := range lines {
			h.Add(headerSetCookie, line)
		}

		return (&http.Response{Header: h}).Cookies()
	}
	names := func(cookies []*http.Cookie) []string {
		out := make([]string, 0, len(cookies))
		for _, c := range cookies {
			out = append(out, c.Name)
		}

		return out
	}

	t.Run("session cookie never expires", func(t *testing.T) {
		kept, expiry, err := keepCookies(set("session=a; Path=/; HttpOnly"), nil, now)
		require.NoError(t, err)
		assert.Equal(t, []string{sessionName}, names(kept))
		assert.TrueT(t, expiry.IsZero())
	})

	t.Run("earliest of Max-Age and Expires", func(t *testing.T) {
		kept, expiry, err := keepCookies(set(
			"session=a; Max-Age=3600",
			"csrf=b; Expires="+now.Add(30*time.Minute).Format(http.TimeFormat),
			"theme=c",
		), nil, now)
		require.NoError(t, err)
		assert.Equal(t, []string{sessionName, "csrf", "theme"}, names(kept))
		assert.EqualT(t, now.Add(30*time.Minute), expiry)
	})

	t.Run("deleted cookies are dropped", func(t *testing.T) {
		kept, _, err := keepCookies(set(
			"old=x; Max-Age=0",
			"older=y; Expires="+now.Add(-time.Hour).Format(http.TimeFormat),
			"session=a",
		), nil, now)
		require.NoError(t, err)
		assert.Equal(t, []string{sessionName}, names(kept))
	})

	t.Run("names filter", func(t *testing.T) {
		kept, expiry, err := keepCookies(set("session=a", "tracking=b; Max-Age=60"), []string{sessionName}, now)
		require.NoError(t, err)
		assert.Equal(t, []string{sessionName}, names(kept))
		assert.TrueT(t, expiry.IsZero(), "the expiry of a dropped cookie does not count")
	})

	t.Run("missing name", func(t *testing.T) {
		_, _, err := keepCookies(set("session=a"), []string{sessionName, "csrf"}, now)
		require.ErrorContains(t, err, `did not set "csrf"`)
	})

	t.Run("no cookie", func(t *testing.T) {
		_, _, err := keepCookies(nil, nil, now)
		require.ErrorContains(t, err, "set no cookie")
	})
}

// loginServer answers POST /login with handler, and counts the calls.
func loginServer(t *testing.T, handler http.HandlerFunc) (SessionConfig, *atomic.Int32) {
	t.Helper()

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		if req.Method != http.MethodPost || req.FormValue("user") != "alice" {
			rw.WriteHeader(http.StatusBadRequest)
			return
		}
		handler(rw, req)
	}))
	t.Cleanup(srv.Close)

	return SessionConfig{
		NewRequest: func(ctx context.Context) (*http.Request, error) {
			form := url.Values{"user": {"alice"}, "password": {"s3cret"}}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/login", strings.NewReader(form.Encode()))
			if err != nil {
				return nil, err
			}
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

			return req, nil
		},
		HTTPClient: srv.Client(),
	}, &calls
}

func TestSessionCookie(t *testing.T) {
	login := func(t *testing.T, cookies ...string) Source[string] {
		t.Helper()

		cfg, _ := loginServer(t, func(rw http.ResponseWriter, _ *http.Request) {
			for _, cookie := range cookies {
				rw.Header().Add(headerSetCookie, cookie)
			}
			rw.WriteHeader(http.StatusNoContent)
		})
		cfg.Names = []string{"ignored"}

		return SessionCookie(sessionName, cfg)
	}

	t.Run("feeds an API key sent as a cookie", func(t *testing.T) {
		source := login(t, "theme=dark", sessionName+"="+sessionValue+"; HttpOnly")

		r := request.New(http.MethodGet, "/", nil)
		w := APIKey(sessionName, "cookie", New(source))
		require.NoError(t, request.Authenticate(t.Context(), w, r, nil))
		assert.EqualT(t, sessionName+"="+sessionValue, r.GetHeaderParams().Get(headerCookie))
	})

	t.Run("returns the expiry of the cookie", func(t *testing.T) {
		before := time.Now()
		_, expiry, err := login(t, "theme=dark; Max-Age=1", sessionName+"="+sessionValue+"; Max-Age=3600")(t.Context())
		require.NoError(t, err)
		assert.TrueT(t, expiry.After(before.Add(time.Minute)))
	})

	t.Run("keeps the last value", func(t *testing.T) {
		value, _, err := login(t, sessionName+"=old", sessionName+"="+sessionValue)(t.Context())
		require.NoError(t, err)
		assert.EqualT(t, sessionValue, value)
	})

	t.Run("cookie not set", func(t *testing.T) {
		_, _, err := login(t, "theme=dark")(t.Context())
		require.Error(t, err)
	})

	t.Run("empty value", func(t *testing.T) {
		_, _, err := login(t, sessionName+"=")(t.Context())
		require.ErrorContains(t, err, `empty "session"`)
	})
}

func TestSessionCookies(t *testing.T) {
	t.Run("cookie set on a redirect", func(t *testing.T) {
		cfg, _ := loginServer(t, func(rw http.ResponseWriter, req *http.Request) {
			rw.Header().Add(headerSetCookie, sessionName+"="+sessionValue+"; Path=/; HttpOnly")
			http.Redirect(rw, req, "/home", http.StatusSeeOther)
		})
		cfg.Names = []string{sessionName}

		cookies, _, err := SessionCookies(cfg)(t.Context())
		require.NoError(t, err)
		require.Len(t, cookies, 1)
		assert.EqualT(t, sessionValue, cookies[0].Value)
	})

	t.Run("login rejected", func(t *testing.T) {
		cfg, _ := loginServer(t, func(rw http.ResponseWriter, _ *http.Request) {
			rw.WriteHeader(http.StatusUnauthorized)
		})

		_, _, err := SessionCookies(cfg)(t.Context())
		require.ErrorContains(t, err, "login returned 401")
	})

	t.Run("NewRequest error", func(t *testing.T) {
		errBad := errors.New("bad request")
		_, _, err := SessionCookies(SessionConfig{
			NewRequest: func(context.Context) (*http.Request, error) { return nil, errBad },
		})(t.Context())
		require.ErrorIs(t, err, errBad)
	})

	t.Run("login unreachable", func(t *testing.T) {
		cfg, _ := loginServer(t, func(http.ResponseWriter, *http.Request) {})
		cfg.HTTPClient = nil // http.DefaultClient

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, _, err := SessionCookies(cfg)(ctx)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("through client.Runtime", func(t *testing.T) {
		cfg, logins := loginServer(t, func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Add(headerSetCookie, sessionName+"="+sessionValue+"; Max-Age=3600; HttpOnly")
			rw.WriteHeader(http.StatusNoContent)
		})
		cfg.Names = []string{sessionName}

		api := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
			if c, err := req.Cookie(sessionName); err != nil || c.Value != sessionValue {
				rw.WriteHeader(http.StatusUnauthorized)
				return
			}
			rw.WriteHeader(http.StatusNoContent)
		}))
		t.Cleanup(api.Close)

		hu, err := url.Parse(api.URL)
		require.NoError(t, err)

		rt := client.New(hu.Host, "/", []string{"http"})
		rt.DefaultAuthentication = Cookies(New(SessionCookies(cfg)))

		for range 3 {
			_, err := rt.SubmitContext(t.Context(), &runtime.ClientOperation{
				ID:          "getThing",
				Method:      http.MethodGet,
				PathPattern: "/thing",
				Params:      runtime.ClientRequestWriterFunc(func(runtime.ClientRequest, strfmt.Registry) error { return nil }),
				Reader: runtime.ClientResponseReaderFunc(func(resp runtime.ClientResponse, _ runtime.Consumer) (any, error) {
					if resp.Code() != http.StatusNoContent {
						return nil, runtime.NewAPIError("unexpected status", nil, resp.Code())
					}
					return resp.Code(), nil
				}),
			})
			require.NoError(t, err)
		}

		assert.EqualT(t, int32(1), logins.Load(), "the cache reuses the session")
	})
}
