// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package opentracing

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/runtime/client"
	"github.com/go-openapi/strfmt"
	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"

	"github.com/opentracing/opentracing-go"
	"github.com/opentracing/opentracing-go/ext"
	"github.com/opentracing/opentracing-go/mocktracer"
)

type tres struct {
}

func (r tres) Code() int {
	return 490
}
func (r tres) Message() string {
	return "the message"
}
func (r tres) GetHeader(_ string) string {
	return "the header"
}
func (r tres) GetHeaders(_ string) []string {
	return []string{"the headers", "the headers2"}
}
func (r tres) Body() io.ReadCloser {
	return io.NopCloser(bytes.NewBufferString("the content"))
}

type mockRuntime struct {
	req runtime.TestClientRequest
}

func (m *mockRuntime) Submit(operation *runtime.ClientOperation) (any, error) {
	_ = operation.Params.WriteToRequest(&m.req, nil)
	_, _ = operation.Reader.ReadResponse(&tres{}, nil)
	return map[string]any{}, nil
}

func testOperation(ctx context.Context) *runtime.ClientOperation {
	return &runtime.ClientOperation{
		ID:                 "getCluster",
		Method:             "GET",
		PathPattern:        "/kubernetes-clusters/{cluster_id}",
		ProducesMediaTypes: []string{"application/json"},
		ConsumesMediaTypes: []string{"application/json"},
		Schemes:            []string{"https"},
		Reader: runtime.ClientResponseReaderFunc(func(runtime.ClientResponse, runtime.Consumer) (any, error) {
			return nil, nil
		}),
		Params: runtime.ClientRequestWriterFunc(func(_ runtime.ClientRequest, _ strfmt.Registry) error {
			return nil
		}),
		AuthInfo: client.PassThroughAuth,
		Context:  ctx,
	}
}

func Test_TracingRuntime_submit(t *testing.T) {
	t.Parallel()
	tracer := mocktracer.New()
	_, ctx := opentracing.StartSpanFromContextWithTracer(context.Background(), tracer, "op")
	testSubmit(t, testOperation(ctx), tracer, 1)
}

func Test_TracingRuntime_submit_nilAuthInfo(t *testing.T) {
	t.Parallel()
	tracer := mocktracer.New()
	_, ctx := opentracing.StartSpanFromContextWithTracer(context.Background(), tracer, "op")
	operation := testOperation(ctx)
	operation.AuthInfo = nil
	testSubmit(t, operation, tracer, 1)
}

func Test_TracingRuntime_submit_nilContext(t *testing.T) {
	t.Parallel()
	tracer := mocktracer.New()
	_, ctx := opentracing.StartSpanFromContextWithTracer(context.Background(), tracer, "op")
	operation := testOperation(ctx)
	operation.Context = nil
	testSubmit(t, operation, tracer, 0) // just don't panic
}

func testSubmit(t *testing.T, operation *runtime.ClientOperation, tracer *mocktracer.MockTracer, expectedSpans int) {

	header := map[string][]string{}
	r := newOpenTracingTransport(&mockRuntime{runtime.TestClientRequest{Headers: header}},
		"remote_host",
		[]opentracing.StartSpanOption{opentracing.Tag{
			Key:   string(ext.PeerService),
			Value: "service",
		}})

	_, err := r.Submit(operation)
	require.NoError(t, err)

	assert.Len(t, tracer.FinishedSpans(), expectedSpans)

	if expectedSpans == 1 {
		span := tracer.FinishedSpans()[0]
		assert.EqualT(t, "getCluster", span.OperationName)
		assert.Equal(t, map[string]any{
			"component":        "go-openapi",
			"http.method":      "GET",
			"http.path":        "/kubernetes-clusters/{cluster_id}",
			"http.status_code": uint16(490),
			"peer.hostname":    "remote_host",
			"peer.service":     "service",
			"span.kind":        ext.SpanKindRPCClientEnum,
			"error":            true,
		}, span.Tags())
	}
}

func Test_injectSpanContext(t *testing.T) {
	t.Parallel()
	tracer := mocktracer.New()
	_, ctx := opentracing.StartSpanFromContextWithTracer(context.Background(), tracer, "op")
	header := map[string][]string{}
	createClientSpan(testOperation(ctx), header, "", nil)

	// values are random - just check that something was injected
	assert.Len(t, header, 3)
}

// notModifiedError mimics the response type generated for a 304 declared in the spec.
type notModifiedError struct{}

func (notModifiedError) Error() string        { return "not modified" }
func (notModifiedError) IsCode(code int) bool { return code == http.StatusNotModified }

func Test_TracingRuntime_notModified(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		status    int
		err       error
		wantError bool
	}{
		{name: "declared 304", status: http.StatusNotModified, err: &notModifiedError{}},
		{name: "wrapped 304", status: http.StatusNotModified, err: fmt.Errorf("wrapped: %w", &notModifiedError{})},
		{name: "undeclared 304", status: http.StatusNotModified, err: runtime.NewAPIError("op", nil, http.StatusNotModified)},
		{name: "invalid 304", status: http.StatusNotModified, err: errors.New("invalid header"), wantError: true},
		{name: "undeclared 302", status: http.StatusFound, err: runtime.NewAPIError("op", nil, http.StatusFound), wantError: true},
		{name: "404", status: http.StatusNotFound, err: runtime.NewAPIError("op", nil, http.StatusNotFound), wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer server.Close()

			tracer := mocktracer.New()
			_, ctx := opentracing.StartSpanFromContextWithTracer(t.Context(), tracer, "op")

			operation := testOperation(ctx)
			operation.Schemes = []string{"http"}
			operation.AuthInfo = nil
			operation.Reader = runtime.ClientResponseReaderFunc(func(runtime.ClientResponse, runtime.Consumer) (any, error) {
				return nil, tc.err
			})

			rt := client.New(strings.TrimPrefix(server.URL, "http://"), "/", []string{"http"})
			_, err := WithOpenTracing(rt).Submit(operation)
			require.ErrorIs(t, err, tc.err)

			spans := tracer.FinishedSpans()
			require.Len(t, spans, 1)
			assert.Equal(t, uint16(tc.status), spans[0].Tag("http.status_code")) //nolint:gosec // HTTP status codes fit in uint16

			if tc.wantError {
				assert.Equal(t, true, spans[0].Tag("error"))
				assert.Len(t, spans[0].Logs(), 1)

				return
			}

			assert.Nil(t, spans[0].Tag("error"))
			assert.Empty(t, spans[0].Logs())
		})
	}
}
