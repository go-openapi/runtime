// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"

	"github.com/go-openapi/runtime/client/internal/request"
)

// fakeClock is a settable clock for WithClock.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now = c.now.Add(d)
}

// countingSource returns "token-<n>" valid for ttl, where n counts the calls.
func countingSource(clock *fakeClock, ttl time.Duration, calls *atomic.Int32) Source[string] {
	return func(_ context.Context) (string, time.Time, error) {
		n := calls.Add(1)
		var expiry time.Time
		if ttl > 0 {
			expiry = clock.Now().Add(ttl)
		}

		return "token-" + strconv.Itoa(int(n)), expiry, nil
	}
}

func TestCache_Expiry(t *testing.T) {
	clock := newFakeClock()
	var calls atomic.Int32
	c := New(countingSource(clock, time.Minute, &calls), WithClock(clock.Now), WithLeeway(10*time.Second))

	v, err := c.Get(t.Context())
	require.NoError(t, err)
	assert.EqualT(t, "token-1", v)

	clock.Advance(49 * time.Second)
	v, err = c.Get(t.Context())
	require.NoError(t, err)
	assert.EqualT(t, "token-1", v, "still outside the leeway")

	clock.Advance(time.Second)
	v, err = c.Get(t.Context())
	require.NoError(t, err)
	assert.EqualT(t, "token-2", v, "50s + 10s leeway reaches the 1m expiry")
	assert.EqualT(t, int32(2), calls.Load())
}

func TestCache_NoExpiry(t *testing.T) {
	clock := newFakeClock()
	var calls atomic.Int32
	c := New(countingSource(clock, 0, &calls), WithClock(clock.Now))

	for range 3 {
		clock.Advance(24 * time.Hour)
		v, err := c.Get(t.Context())
		require.NoError(t, err)
		assert.EqualT(t, "token-1", v)
	}
	assert.EqualT(t, int32(1), calls.Load())
}

func TestCache_Invalidate(t *testing.T) {
	clock := newFakeClock()
	var calls atomic.Int32
	c := New(countingSource(clock, time.Hour, &calls), WithClock(clock.Now))

	_, err := c.Get(t.Context())
	require.NoError(t, err)

	c.Invalidate()
	v, err := c.Get(t.Context())
	require.NoError(t, err)
	assert.EqualT(t, "token-2", v)
}

func TestCache_ErrorIsNotCached(t *testing.T) {
	errDown := errors.New("token endpoint down")
	var calls atomic.Int32
	c := New(Source[string](func(_ context.Context) (string, time.Time, error) {
		if calls.Add(1) == 1 {
			return "", time.Time{}, errDown
		}
		return "token", time.Time{}, nil
	}))

	_, err := c.Get(t.Context())
	require.ErrorIs(t, err, errDown)

	v, err := c.Get(t.Context())
	require.NoError(t, err)
	assert.EqualT(t, "token", v)
}

func TestCache_NegativeLeeway(t *testing.T) {
	c := New(Source[string](nil), WithLeeway(-time.Second), WithClock(nil))
	assert.EqualT(t, time.Duration(0), c.leeway)
	assert.NotNil(t, c.now)
}

// blockingSource blocks every call until release is closed, and counts calls.
type blockingSource struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func newBlockingSource() *blockingSource {
	return &blockingSource{started: make(chan struct{}), release: make(chan struct{})}
}

func (b *blockingSource) source(ctx context.Context) (string, time.Time, error) {
	b.calls.Add(1)
	b.once.Do(func() { close(b.started) })

	select {
	case <-b.release:
		return "token", time.Time{}, nil
	case <-ctx.Done():
		return "", time.Time{}, ctx.Err()
	}
}

func TestCache_SingleFlight(t *testing.T) {
	b := newBlockingSource()
	c := New(b.source)

	const goroutines = 20
	var wg sync.WaitGroup
	results := make([]string, goroutines)
	errs := make([]error, goroutines)

	for i := range goroutines {
		wg.Go(func() {
			results[i], errs[i] = c.Get(t.Context())
		})
	}

	<-b.started
	close(b.release)
	wg.Wait()

	for i := range goroutines {
		require.NoError(t, errs[i])
		assert.EqualT(t, "token", results[i])
	}
	assert.EqualT(t, int32(1), b.calls.Load())
}

func TestCache_WaiterContextDone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBlockingSource()
		c := New(b.source)

		leader := make(chan error, 1)
		go func() {
			_, err := c.Get(t.Context())
			leader <- err
		}()
		synctest.Wait()

		ctx, cancel := context.WithCancel(t.Context())
		waiter := make(chan error, 1)
		go func() {
			_, err := c.Get(ctx)
			waiter <- err
		}()
		synctest.Wait()

		cancel()
		require.ErrorIs(t, <-waiter, context.Canceled)

		close(b.release)
		require.NoError(t, <-leader)
		assert.EqualT(t, int32(1), b.calls.Load())
	})
}

func TestCache_LeaderCanceledWaiterRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBlockingSource()
		c := New(b.source)

		leaderCtx, cancelLeader := context.WithCancel(t.Context())
		leader := make(chan error, 1)
		go func() {
			_, err := c.Get(leaderCtx)
			leader <- err
		}()
		synctest.Wait()

		var waiterValue string
		waiter := make(chan error, 1)
		go func() {
			var err error
			waiterValue, err = c.Get(t.Context())
			waiter <- err
		}()
		synctest.Wait() // the waiter is parked on the in-flight fetch

		cancelLeader()
		require.ErrorIs(t, <-leader, context.Canceled)
		synctest.Wait() // the waiter has started its own fetch

		close(b.release)
		require.NoError(t, <-waiter)
		assert.EqualT(t, "token", waiterValue)
		assert.EqualT(t, int32(2), b.calls.Load(), "the waiter runs its own fetch")
	})
}

func TestCache_SourcePanics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var calls atomic.Int32
		c := New(Source[string](func(_ context.Context) (string, time.Time, error) {
			calls.Add(1)
			<-release
			panic("boom")
		}))

		leader := make(chan any, 1)
		go func() {
			defer func() { leader <- recover() }()
			_, _ = c.Get(t.Context())
		}()
		synctest.Wait()

		waiter := make(chan error, 1)
		go func() {
			_, err := c.Get(t.Context())
			waiter <- err
		}()
		synctest.Wait()

		close(release)
		assert.Equal(t, "boom", <-leader)
		require.ErrorIs(t, <-waiter, errSourcePanicked)
		assert.EqualT(t, int32(1), calls.Load())
	})
}

func TestStatic(t *testing.T) {
	t.Run("should return the value", func(t *testing.T) {
		value, err := Static("the-key").Get(t.Context())
		require.NoError(t, err)
		assert.EqualT(t, "the-key", value)
	})

	t.Run("should keep the value after Invalidate", func(t *testing.T) {
		cache := Static("the-key")
		cache.Invalidate()
		value, err := cache.Get(t.Context())
		require.NoError(t, err)
		assert.EqualT(t, "the-key", value)
	})

	t.Run("should fail on an empty value", func(t *testing.T) {
		_, err := Static("").Get(t.Context())
		require.ErrorIs(t, err, errEmptyStatic)

		_, err = Static(UserPassword{}).Get(t.Context())
		require.ErrorIs(t, err, errEmptyStatic)

		_, err = Static(Token{}).Get(t.Context())
		require.ErrorIs(t, err, errEmptyStatic)
	})

	t.Run("should fail the request on an empty value", func(t *testing.T) {
		r := request.New(http.MethodGet, "/", nil)
		require.ErrorIs(t, request.Authenticate(t.Context(), Bearer(Static("")), r, nil), errEmptyStatic)
	})
}
