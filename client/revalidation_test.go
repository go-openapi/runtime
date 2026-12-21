// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"go.opentelemetry.io/otel/codes"
	tracesdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/strfmt"
	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"
)

const (
	testTag  = `"v1"`
	testDate = "Mon, 21 Dec 2026 10:00:00 GMT"
)

// revalidationServer answers with the status, headers and body of the test case,
// and records the conditional headers of each request.
type revalidationServer struct {
	status  int
	header  http.Header
	body    string
	calls   atomic.Int32
	request http.Header
}

func (s *revalidationServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.calls.Add(1)
	s.request = r.Header.Clone()

	maps.Copy(w.Header(), s.header)

	w.WriteHeader(s.status)
	_, _ = io.WriteString(w, s.body)
}

// revalidationOperation returns an operation whose reader decodes a 200 response into a list of strings,
// like a generated reader, and counts its calls.
func revalidationOperation(reads *int) *runtime.ClientOperation {
	return &runtime.ClientOperation{
		ID:                 "listProducts",
		Method:             http.MethodGet,
		PathPattern:        "/products",
		ProducesMediaTypes: []string{runtime.JSONMime},
		Schemes:            []string{schemeHTTP},
		Params: runtime.ClientRequestWriterFunc(func(runtime.ClientRequest, strfmt.Registry) error {
			return nil
		}),
		Reader: runtime.ClientResponseReaderFunc(func(resp runtime.ClientResponse, consumer runtime.Consumer) (any, error) {
			*reads++

			switch resp.Code() {
			case http.StatusOK:
				var payload []string
				if err := consumer.Consume(resp.Body(), &payload); err != nil {
					return nil, err
				}

				return payload, nil
			case http.StatusNotModified:
				return nil, &declaredNotModifiedError{}
			default:
				return nil, runtime.NewAPIError("listProducts", nil, resp.Code())
			}
		}),
	}
}

func submitRevalidation(t *testing.T, server *revalidationServer, v *Revalidators, tweak ...func(*runtime.ClientOperation)) (any, int, error) {
	t.Helper()

	ts := httptest.NewServer(server)
	t.Cleanup(ts.Close)

	var reads int
	op := revalidationOperation(&reads)
	for _, fn := range tweak {
		fn(op)
	}
	WithRevalidation(v)(op)

	rt := New(strings.TrimPrefix(ts.URL, "http://"), "/", []string{schemeHTTP})
	result, err := rt.SubmitContext(t.Context(), op)

	return result, reads, err
}

func jsonHeader(pairs ...string) http.Header {
	h := http.Header{runtime.HeaderContentType: {runtime.JSONMime}}
	for i := 0; i+1 < len(pairs); i += 2 {
		h.Set(pairs[i], pairs[i+1])
	}

	return h
}

func TestWithRevalidation(t *testing.T) {
	t.Parallel()

	t.Run("should send no condition and capture validators on a first call", func(t *testing.T) {
		t.Parallel()
		server := &revalidationServer{
			status: http.StatusOK,
			header: jsonHeader(headerETag, testTag, headerLastModified, testDate),
			body:   `["a"]`,
		}
		var v Revalidators

		result, reads, err := submitRevalidation(t, server, &v)
		require.NoError(t, err)

		assert.Equal(t, []string{"a"}, result)
		assert.EqualT(t, 1, reads)
		assert.Empty(t, server.request.Get(headerIfNoneMatch))
		assert.Empty(t, server.request.Get(headerIfModifiedSince))
		assert.Equal(t, Revalidators{ETag: testTag, LastModified: testDate}, v)
	})

	t.Run("should send both conditions and return ErrNotModified on 304", func(t *testing.T) {
		t.Parallel()
		server := &revalidationServer{
			status: http.StatusNotModified,
			header: http.Header{headerETag: {`W/"v1"`}},
		}
		v := Revalidators{ETag: testTag, LastModified: testDate}

		result, reads, err := submitRevalidation(t, server, &v)
		require.ErrorIs(t, err, ErrNotModified)

		assert.Nil(t, result)
		assert.EqualT(t, 0, reads)
		assert.EqualT(t, testTag, server.request.Get(headerIfNoneMatch))
		assert.EqualT(t, testDate, server.request.Get(headerIfModifiedSince))
		assert.Equal(t, Revalidators{ETag: `W/"v1"`, LastModified: testDate}, v, "non-empty headers of the 304 replace the fields")
	})

	t.Run("should send If-Modified-Since alone", func(t *testing.T) {
		t.Parallel()
		server := &revalidationServer{
			status: http.StatusNotModified,
			header: http.Header{headerLastModified: {"Mon, 21 Dec 2026 11:00:00 GMT"}},
		}
		v := Revalidators{LastModified: testDate}

		_, _, err := submitRevalidation(t, server, &v)
		require.ErrorIs(t, err, ErrNotModified)

		assert.Empty(t, server.request.Get(headerIfNoneMatch))
		assert.EqualT(t, testDate, server.request.Get(headerIfModifiedSince))
		assert.Equal(t, Revalidators{LastModified: "Mon, 21 Dec 2026 11:00:00 GMT"}, v)
	})

	t.Run("should pass a 304 to the reader when no condition was sent", func(t *testing.T) {
		t.Parallel()
		server := &revalidationServer{status: http.StatusNotModified, header: http.Header{headerETag: {testTag}}}
		var v Revalidators

		_, reads, err := submitRevalidation(t, server, &v)
		require.ErrorAs(t, err, new(*declaredNotModifiedError))

		assert.EqualT(t, 1, reads)
		assert.Equal(t, Revalidators{}, v)
	})

	t.Run("should decode a 200 with a new ETag and replace the validators", func(t *testing.T) {
		t.Parallel()
		server := &revalidationServer{
			status: http.StatusOK,
			header: jsonHeader(headerETag, `"v2"`),
			body:   `["b"]`,
		}
		v := Revalidators{ETag: testTag, LastModified: testDate}

		result, reads, err := submitRevalidation(t, server, &v)
		require.NoError(t, err)

		assert.Equal(t, []string{"b"}, result)
		assert.EqualT(t, 1, reads)
		assert.Equal(t, Revalidators{ETag: `"v2"`}, v, "a field is emptied when the response lacks its header")
	})

	t.Run("should not compare dates on a 200", func(t *testing.T) {
		t.Parallel()
		server := &revalidationServer{
			status: http.StatusOK,
			header: jsonHeader(headerLastModified, testDate),
			body:   `["a"]`,
		}
		v := Revalidators{LastModified: testDate}

		_, reads, err := submitRevalidation(t, server, &v)
		require.NoError(t, err)

		assert.EqualT(t, 1, reads)
	})

	t.Run("should leave validators unchanged when decoding fails", func(t *testing.T) {
		t.Parallel()
		server := &revalidationServer{
			status: http.StatusOK,
			header: jsonHeader(headerETag, `"v2"`),
			body:   `not json`,
		}
		v := Revalidators{ETag: testTag}

		_, _, err := submitRevalidation(t, server, &v)
		require.Error(t, err)
		require.NotErrorIs(t, err, ErrNotModified)

		assert.Equal(t, Revalidators{ETag: testTag}, v)
	})

	t.Run("should leave validators unchanged on other statuses", func(t *testing.T) {
		t.Parallel()
		server := &revalidationServer{status: http.StatusNotFound, header: jsonHeader(headerETag, `"v2"`)}
		v := Revalidators{ETag: testTag}

		_, reads, err := submitRevalidation(t, server, &v)
		var apiErr *runtime.APIError
		require.ErrorAs(t, err, &apiErr)

		assert.EqualT(t, http.StatusNotFound, apiErr.Code)
		assert.EqualT(t, 1, reads)
		assert.Equal(t, Revalidators{ETag: testTag}, v)
	})

	t.Run("should reject a method other than GET before sending", func(t *testing.T) {
		t.Parallel()

		for _, method := range []string{http.MethodHead, http.MethodPut, http.MethodPost} {
			server := &revalidationServer{status: http.StatusOK}
			v := Revalidators{ETag: testTag}

			_, _, err := submitRevalidation(t, server, &v, func(op *runtime.ClientOperation) {
				op.Method = method
			})
			require.ErrorContains(t, err, "GET operations only")

			assert.EqualT(t, int32(0), server.calls.Load())
		}
	})

	t.Run("should override the condition set by the parameters only when set", func(t *testing.T) {
		t.Parallel()

		setByParams := func(op *runtime.ClientOperation) {
			op.Params = runtime.ClientRequestWriterFunc(func(req runtime.ClientRequest, _ strfmt.Registry) error {
				return req.SetHeaderParam(headerIfNoneMatch, `"from-params"`)
			})
		}

		server := &revalidationServer{status: http.StatusOK, header: jsonHeader(), body: `[]`}
		_, _, err := submitRevalidation(t, server, &Revalidators{ETag: testTag}, setByParams)
		require.NoError(t, err)
		assert.EqualT(t, testTag, server.request.Get(headerIfNoneMatch))

		server = &revalidationServer{status: http.StatusOK, header: jsonHeader(), body: `[]`}
		_, _, err = submitRevalidation(t, server, &Revalidators{}, setByParams)
		require.NoError(t, err)
		assert.EqualT(t, `"from-params"`, server.request.Get(headerIfNoneMatch))
	})

	t.Run("should return the error of the parameters", func(t *testing.T) {
		t.Parallel()
		errParams := errors.New("bad parameter")
		server := &revalidationServer{status: http.StatusOK}

		_, _, err := submitRevalidation(t, server, &Revalidators{ETag: testTag}, func(op *runtime.ClientOperation) {
			op.Params = runtime.ClientRequestWriterFunc(func(runtime.ClientRequest, strfmt.Registry) error {
				return errParams
			})
		})
		require.ErrorIs(t, err, errParams)
	})

	t.Run("should leave the operation unchanged with a nil pointer", func(t *testing.T) {
		t.Parallel()
		server := &revalidationServer{status: http.StatusNotModified}

		_, reads, err := submitRevalidation(t, server, nil, func(op *runtime.ClientOperation) {
			op.Method = http.MethodPost
		})
		require.ErrorAs(t, err, new(*declaredNotModifiedError))

		assert.EqualT(t, 1, reads)
		assert.Empty(t, server.request.Get(headerIfNoneMatch))
	})

	t.Run("should fail on a 304 with an unregistered Content-Type", func(t *testing.T) {
		t.Parallel()
		// net/http removes Content-Type from a 304, so the test writes the response itself.
		// The runtime selects the consumer before it calls the reader, which never runs.
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			conn, buf, err := http.NewResponseController(w).Hijack()
			if err != nil {
				return
			}
			defer conn.Close()

			_, _ = buf.WriteString("HTTP/1.1 304 Not Modified\r\nContent-Type: application/x-unknown\r\nConnection: close\r\n\r\n")
			_ = buf.Flush()
		}))
		defer ts.Close()

		var reads int
		op := revalidationOperation(&reads)
		WithRevalidation(&Revalidators{ETag: testTag})(op)

		rt := New(strings.TrimPrefix(ts.URL, "http://"), "/", []string{schemeHTTP})
		_, err := rt.SubmitContext(t.Context(), op)
		require.ErrorContains(t, err, "no consumer")

		assert.EqualT(t, 0, reads)
	})
}

func TestWithRevalidation_sameETag(t *testing.T) {
	t.Parallel()

	t.Run("should not decode a 200 with the ETag that was sent", func(t *testing.T) {
		t.Parallel()

		for _, received := range []string{testTag, `W/"v1"`} {
			server := &revalidationServer{
				status: http.StatusOK,
				header: jsonHeader(headerETag, received),
				body:   `not json`,
			}
			v := Revalidators{ETag: testTag, LastModified: testDate}

			_, reads, err := submitRevalidation(t, server, &v)
			require.ErrorIs(t, err, ErrNotModified)

			assert.EqualT(t, 0, reads)
			assert.Equal(t, Revalidators{ETag: received, LastModified: testDate}, v)
		}
	})

	t.Run("should not decode a 200 with the same unquoted ETag", func(t *testing.T) {
		t.Parallel()
		server := &revalidationServer{
			status: http.StatusOK,
			header: jsonHeader(headerETag, "v1"),
			body:   `not json`,
		}
		v := Revalidators{ETag: "v1"}

		_, reads, err := submitRevalidation(t, server, &v)
		require.ErrorIs(t, err, ErrNotModified)

		assert.EqualT(t, 0, reads)
		assert.EqualT(t, "v1", server.request.Get(headerIfNoneMatch))
	})

	t.Run("should decode a 200 with a different unquoted ETag", func(t *testing.T) {
		t.Parallel()

		for _, received := range []string{"v2", "W/v1", `"v1"`} {
			server := &revalidationServer{
				status: http.StatusOK,
				header: jsonHeader(headerETag, received),
				body:   `["b"]`,
			}
			v := Revalidators{ETag: "v1"}

			_, reads, err := submitRevalidation(t, server, &v)
			require.NoError(t, err)

			assert.EqualT(t, 1, reads)
			assert.EqualT(t, received, v.ETag)
		}
	})
}

func TestErrNotModified(t *testing.T) {
	t.Parallel()

	var status runtime.ClientResponseStatus
	require.ErrorAs(t, ErrNotModified, &status)

	assert.True(t, status.IsCode(http.StatusNotModified))
	assert.True(t, status.IsRedirect())
	assert.False(t, status.IsSuccess())
	assert.False(t, status.IsClientError())
	assert.False(t, status.IsServerError())
	assert.EqualT(t, http.StatusNotModified, ErrNotModified.(interface{ Code() int }).Code()) //nolint:forcetypeassert // ErrNotModified has a single concrete type
	assert.EqualT(t, "not modified", ErrNotModified.Error())
}

func TestWithRevalidation_openTelemetry(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotModified)
	}))
	defer server.Close()

	exporter := tracetest.NewInMemoryExporter()
	tp := tracesdk.NewTracerProvider(tracesdk.WithSyncer(exporter))

	var reads int
	op := revalidationOperation(&reads)
	WithRevalidation(&Revalidators{ETag: testTag})(op)

	rt := New(strings.TrimPrefix(server.URL, "http://"), "/", []string{schemeHTTP})
	_, err := rt.WithOpenTelemetry(WithTracerProvider(tp)).SubmitContext(context.Background(), op)
	require.ErrorIs(t, err, ErrNotModified)

	spans := exporter.GetSpans()
	require.Len(t, spans, 1)
	assert.EqualT(t, codes.Unset, spans[0].Status.Code)
}
