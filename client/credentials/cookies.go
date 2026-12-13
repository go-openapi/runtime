// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/go-openapi/strfmt"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/runtime/client"
)

// maxLoginDrain caps how much of a login response body is read before it is
// closed, so the connection can be reused.
const maxLoginDrain = 64 << 10

var errNoCookie = errors.New("cookies: no cookie to send")

// Cookies returns a writer that adds the cookies read from c to the Cookie
// header on each request.
//
// Only the name and value of each cookie are sent. A cookie with an invalid
// name or value fails the request, and so does an empty list.
//
// For a single cookie held as a string, use [APIKey] with in set to "cookie".
func Cookies(c *Cache[[]*http.Cookie]) runtime.ClientAuthInfoWriter {
	return fromCache(c, func(cookies []*http.Cookie) runtime.ClientAuthInfoWriter {
		return runtime.ClientAuthInfoWriterFunc(func(r runtime.ClientRequest, reg strfmt.Registry) error {
			if len(cookies) == 0 {
				return errNoCookie
			}

			for _, cookie := range cookies {
				if err := client.APIKeyAuth(cookie.Name, "cookie", cookie.Value).AuthenticateRequest(r, reg); err != nil {
					return err
				}
			}

			return nil
		})
	})
}

// SessionConfig configures a [SessionCookies] source.
type SessionConfig struct {
	// NewRequest builds the login request, for example a POST of a user and
	// password to the login endpoint of the API. It is called for each login,
	// with the context of the request that needs the cookies.
	NewRequest func(ctx context.Context) (*http.Request, error)

	// Names lists the cookies to keep. When it is empty, the source keeps
	// every cookie the login response sets.
	Names []string

	// HTTPClient defaults to [http.DefaultClient]. The source does not follow
	// redirects, whatever the CheckRedirect of the client.
	HTTPClient *http.Client
}

// SessionCookies returns a source that logs in and keeps the cookies set by
// the login response.
//
// A response with a status of 400 or more fails. So does a response without
// the cookies in [SessionConfig.Names], or without any cookie when Names is
// empty. The source does not follow redirects: many login endpoints set the
// cookie on a 302 or 303 response.
//
// The cookies expire at the earliest Max-Age or Expires among them. Session
// cookies, which have neither, never expire: call [Cache.Invalidate] when the
// server rejects them.
func SessionCookies(cfg SessionConfig) Source[[]*http.Cookie] {
	httpClient := http.Client{}
	if cfg.HTTPClient != nil {
		httpClient = *cfg.HTTPClient
	}
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	return func(ctx context.Context) ([]*http.Cookie, time.Time, error) {
		req, err := cfg.NewRequest(ctx)
		if err != nil {
			return nil, time.Time{}, err
		}

		resp, err := httpClient.Do(req.WithContext(ctx))
		if err != nil {
			return nil, time.Time{}, err
		}
		defer func() {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxLoginDrain))
			_ = resp.Body.Close()
		}()

		if resp.StatusCode >= http.StatusBadRequest {
			return nil, time.Time{}, fmt.Errorf("session cookies: login returned %d", resp.StatusCode)
		}

		return keepCookies(resp.Cookies(), cfg.Names, time.Now())
	}
}

// SessionCookie returns a source that logs in like [SessionCookies], and keeps
// the value of the cookie called name.
//
// Use it with [APIKey] and in set to "cookie", when the API reads one cookie.
// name replaces [SessionConfig.Names]. A login response that does not set the
// cookie fails, and so does an empty value.
func SessionCookie(name string, cfg SessionConfig) Source[string] {
	cfg.Names = []string{name}
	login := SessionCookies(cfg)

	return func(ctx context.Context) (string, time.Time, error) {
		cookies, expiry, err := login(ctx)
		if err != nil {
			return "", time.Time{}, err
		}

		// a response that sets the cookie twice replaces the first value
		value := cookies[len(cookies)-1].Value
		if value == "" {
			return "", time.Time{}, fmt.Errorf("session cookies: the login response set an empty %q", name)
		}

		return value, expiry, nil
	}
}

// keepCookies selects the cookies to keep among set, and returns their
// earliest expiry.
//
// A cookie with a negative Max-Age or an Expires in the past deletes the
// cookie: it is dropped.
func keepCookies(set []*http.Cookie, names []string, now time.Time) ([]*http.Cookie, time.Time, error) {
	var (
		kept   []*http.Cookie
		expiry time.Time
	)

	for _, cookie := range set {
		if len(names) > 0 && !slices.Contains(names, cookie.Name) {
			continue
		}

		var expires time.Time
		switch {
		case cookie.MaxAge < 0:
			continue
		case cookie.MaxAge > 0:
			expires = now.Add(time.Duration(cookie.MaxAge) * time.Second)
		case !cookie.Expires.IsZero():
			if !cookie.Expires.After(now) {
				continue
			}
			expires = cookie.Expires
		}

		if !expires.IsZero() && (expiry.IsZero() || expires.Before(expiry)) {
			expiry = expires
		}
		kept = append(kept, cookie)
	}

	if len(kept) == 0 {
		return nil, time.Time{}, errors.New("session cookies: the login response set no cookie")
	}

	for _, name := range names {
		if !slices.ContainsFunc(kept, func(c *http.Cookie) bool { return c.Name == name }) {
			return nil, time.Time{}, fmt.Errorf("session cookies: the login response did not set %q", name)
		}
	}

	return kept, expiry, nil
}
