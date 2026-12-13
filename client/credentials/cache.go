// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"context"
	"errors"
	"sync"
	"time"
)

// DefaultLeeway is the time before expiry at which a [Cache] fetches a new value.
const DefaultLeeway = 10 * time.Second

// Source fetches a credential and returns it with its expiry.
//
// A zero expiry means the credential does not expire.
type Source[T any] func(ctx context.Context) (value T, expiry time.Time, err error)

// Option configures a [Cache].
type Option func(*options)

type options struct {
	leeway time.Duration
	now    func() time.Time
}

// WithLeeway sets how long before expiry the cache fetches a new value.
//
// The default is [DefaultLeeway]. A negative leeway is treated as zero.
func WithLeeway(leeway time.Duration) Option {
	return func(o *options) {
		o.leeway = max(leeway, 0)
	}
}

// WithClock replaces [time.Now] in the cache, for tests.
func WithClock(now func() time.Time) Option {
	return func(o *options) {
		if now != nil {
			o.now = now
		}
	}
}

// Cache holds the last value returned by a [Source], until it expires.
//
// A Cache is safe for concurrent use. Build it with [New].
type Cache[T any] struct {
	options

	src Source[T]

	mu       sync.Mutex
	value    T
	expiry   time.Time
	valid    bool
	inflight *fetch[T]
}

// fetch is one call to the source, shared by the goroutines waiting for it.
type fetch[T any] struct {
	done  chan struct{}
	value T
	err   error
}

// New returns a [Cache] over src.
func New[T any](src Source[T], opts ...Option) *Cache[T] {
	c := &Cache[T]{
		src: src,
		options: options{
			leeway: DefaultLeeway,
			now:    time.Now,
		},
	}
	for _, apply := range opts {
		apply(&c.options)
	}

	return c
}

// Static returns a [Cache] that always holds value, for a credential that does not change.
//
// If value is the zero value of T, [Cache.Get] returns an error, and so does a request that needs the
// credential. This happens for example when value comes from an environment variable that is not set.
//
// T cannot be a slice: for a cookie with a fixed value, use [APIKey] with in set to "cookie".
func Static[T comparable](value T) *Cache[T] {
	return New(func(context.Context) (T, time.Time, error) {
		var zero T
		if value == zero {
			return zero, time.Time{}, errEmptyStatic
		}

		return value, time.Time{}, nil
	})
}

// Get returns the cached value, or calls the source when the value is
// missing, invalidated, or expires within the leeway.
//
// Concurrent callers wait for the same call to the source. A caller stops
// waiting when its own ctx is done. When the source fails, Get returns the
// error and keeps no value: the next call tries again. When the call failed
// only because the ctx of the goroutine that ran it was done, the other
// callers try again with their own ctx.
func (c *Cache[T]) Get(ctx context.Context) (T, error) {
	var zero T

	for {
		c.mu.Lock()
		if c.fresh() {
			value := c.value
			c.mu.Unlock()

			return value, nil
		}

		if f := c.inflight; f != nil {
			c.mu.Unlock()

			select {
			case <-ctx.Done():
				return zero, ctx.Err()
			case <-f.done:
			}

			if f.err == nil {
				return f.value, nil
			}
			if isContextError(f.err) && ctx.Err() == nil {
				continue
			}

			return zero, f.err
		}

		f := &fetch[T]{done: make(chan struct{})}
		c.inflight = f
		c.mu.Unlock()

		c.run(ctx, f)

		return f.value, f.err
	}
}

// Invalidate drops the cached value. The next [Cache.Get] calls the source.
//
// Use it when the server rejects a credential that the cache still holds
// as valid, for example after a 401 for a revoked token.
func (c *Cache[T]) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()

	var zero T
	c.value = zero
	c.valid = false
}

// fresh reports whether the cached value can be used. c.mu must be held.
func (c *Cache[T]) fresh() bool {
	if !c.valid {
		return false
	}
	if c.expiry.IsZero() {
		return true
	}

	return c.now().Add(c.leeway).Before(c.expiry)
}

// run calls the source and publishes the result to f and to the cache.
// The deferred block also runs if the source panics, so waiters are released.
func (c *Cache[T]) run(ctx context.Context, f *fetch[T]) {
	var expiry time.Time
	f.err = errSourcePanicked

	defer func() {
		c.mu.Lock()
		if f.err == nil {
			c.value, c.expiry, c.valid = f.value, expiry, true
		}
		c.inflight = nil
		c.mu.Unlock()

		close(f.done)
	}()

	f.value, expiry, f.err = c.src(ctx)
}

var (
	errSourcePanicked = errors.New("credentials: source panicked")
	errEmptyStatic    = errors.New("credentials: the static credential is empty")
)

func isContextError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
