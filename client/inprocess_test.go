// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/strfmt"
	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"
)

func TestInProcessTransport_Submit(t *testing.T) {
	type pet struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}

	var seen *http.Request
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r
		var in pet
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		in.ID = 7
		w.Header().Set("Content-Type", runtime.JSONMime)
		w.Header().Set("X-Trace", r.Header.Get("X-Trace"))
		w.WriteHeader(http.StatusCreated)
		assert.NoError(t, json.NewEncoder(w).Encode(in))
	})

	rt := New("pets.local", "/api", []string{"http"})
	rt.Transport = InProcessTransport(handler)

	res, err := rt.SubmitContext(t.Context(), &runtime.ClientOperation{
		ID:          "addPet",
		Method:      http.MethodPost,
		PathPattern: "/pets/{kind}",
		Params: runtime.ClientRequestWriterFunc(func(r runtime.ClientRequest, _ strfmt.Registry) error {
			_ = r.SetPathParam("kind", "dog")
			_ = r.SetQueryParam("dry", "true")
			_ = r.SetHeaderParam("X-Trace", "abc")

			return r.SetBodyParam(pet{Name: "rex"})
		}),
		Reader: runtime.ClientResponseReaderFunc(func(r runtime.ClientResponse, c runtime.Consumer) (any, error) {
			if r.Code() != http.StatusCreated {
				return nil, errors.New(r.Message())
			}
			assert.EqualT(t, "abc", r.GetHeader("X-Trace"))
			var out pet
			err := c.Consume(r.Body(), &out)

			return out, err
		}),
	})
	require.NoError(t, err)
	assert.Equal(t, pet{ID: 7, Name: "rex"}, res)

	// the handler gets a request shaped as a server request
	require.NotNil(t, seen)
	assert.EqualT(t, "/api/pets/dog?dry=true", seen.RequestURI)
	assert.EqualT(t, "/api/pets/dog", seen.URL.Path)
	assert.Empty(t, seen.URL.Host)
	assert.EqualT(t, "pets.local", seen.Host)
	assert.EqualT(t, inProcessRemoteAddr, seen.RemoteAddr)
	assert.Nil(t, seen.TLS)
}

func TestInProcessTransport(t *testing.T) {
	get := func(t *testing.T, h http.Handler) (*http.Response, error) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://inprocess/x", nil)
		require.NoError(t, err)

		return InProcessTransport(h).RoundTrip(req)
	}

	t.Run("handler that writes nothing returns 200", func(t *testing.T) {
		res, err := get(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		require.NoError(t, err)
		defer res.Body.Close()
		assert.EqualT(t, http.StatusOK, res.StatusCode)
		assert.EqualT(t, "200 OK", res.Status)
		body, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		assert.Empty(t, body)
	})

	t.Run("headers set after WriteHeader are ignored", func(t *testing.T) {
		res, err := get(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Before", "1")
			w.WriteHeader(http.StatusAccepted)
			w.Header().Set("X-After", "1")
		}))
		require.NoError(t, err)
		defer res.Body.Close()
		assert.EqualT(t, http.StatusAccepted, res.StatusCode)
		assert.EqualT(t, "1", res.Header.Get("X-Before"))
		assert.Empty(t, res.Header.Get("X-After"))
	})

	t.Run("informational status is skipped", func(t *testing.T) {
		res, err := get(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			w.WriteHeader(http.StatusNoContent)
		}))
		require.NoError(t, err)
		defer res.Body.Close()
		assert.EqualT(t, http.StatusNoContent, res.StatusCode)
	})

	t.Run("client reads a streamed response while the handler runs", func(t *testing.T) {
		release := make(chan struct{})
		res, err := get(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("first;"))
			flusher, ok := w.(http.Flusher)
			assert.TrueT(t, ok)
			if ok {
				flusher.Flush()
			}
			<-release
			_, _ = w.Write([]byte("second"))
		}))
		require.NoError(t, err)
		defer res.Body.Close()

		buf := make([]byte, len("first;"))
		_, err = io.ReadFull(res.Body, buf)
		require.NoError(t, err)
		assert.EqualT(t, "first;", string(buf))

		close(release)
		rest, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		assert.EqualT(t, "second", string(rest))
	})

	t.Run("closing the body cancels the handler", func(t *testing.T) {
		done := make(chan error, 1)
		res, err := get(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("first"))
			<-r.Context().Done()
			_, werr := w.Write([]byte("second"))
			done <- werr
		}))
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())

		select {
		case werr := <-done:
			require.Error(t, werr)
		case <-time.After(5 * time.Second):
			t.Fatal("the handler was not cancelled")
		}
	})

	t.Run("cancelled context unblocks a handler writing to an unread body", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, werr := w.Write([]byte("nobody reads this")) // ignores the context
			done <- werr
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://inprocess/x", nil)
		require.NoError(t, err)

		res, err := InProcessTransport(h).RoundTrip(req)
		require.NoError(t, err)
		defer res.Body.Close()
		cancel()

		select {
		case werr := <-done:
			require.ErrorIs(t, werr, io.ErrClosedPipe)
		case <-time.After(5 * time.Second):
			t.Fatal("the handler is still blocked")
		}

		_, err = io.ReadAll(res.Body)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("cancelled context before the status is written", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		handlerDone := make(chan struct{})
		h := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			defer close(handlerDone)
			cancel()
			<-r.Context().Done()
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://inprocess/x", nil)
		require.NoError(t, err)

		_, err = InProcessTransport(h).RoundTrip(req) //nolint:bodyclose // no response on error
		require.ErrorIs(t, err, context.Canceled)
		<-handlerDone
	})

	t.Run("panic before the status is returned as an error", func(t *testing.T) {
		_, err := get(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { //nolint:bodyclose // no response on error
			panic("boom")
		}))
		require.Error(t, err)
		assert.StringContainsT(t, err.Error(), "boom")
	})

	t.Run("panic after the status breaks the body", func(t *testing.T) {
		res, err := get(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("partial"))
			panic("boom")
		}))
		require.NoError(t, err)
		defer res.Body.Close()
		_, err = io.ReadAll(res.Body)
		require.Error(t, err)
		assert.StringContainsT(t, err.Error(), "boom")
	})

	t.Run("request body is closed when the handler returns", func(t *testing.T) {
		body := &trackClose{Reader: strings.NewReader("unread")}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://inprocess/x", body)
		require.NoError(t, err)

		res, err := InProcessTransport(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).RoundTrip(req)
		require.NoError(t, err)
		_, _ = io.ReadAll(res.Body)
		require.NoError(t, res.Body.Close())

		assert.Eventually(t, body.closed.Load, time.Second, time.Millisecond)
	})
}

type trackClose struct {
	io.Reader

	closed atomic.Bool
}

func (c *trackClose) Close() error {
	c.closed.Store(true)

	return nil
}
