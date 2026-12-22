// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
)

// inProcessRemoteAddr is the RemoteAddr of the requests built by [InProcessTransport].
const inProcessRemoteAddr = "127.0.0.1:0"

// InProcessTransport returns an [http.RoundTripper] that serves each request
// with handler, in the same process, with no network connection.
//
// Set it as the Transport of a [Runtime] to call a server handler, such as the
// one a go-swagger server returns from Serve, with the generated client:
//
//	rt := client.New("localhost", "/api", []string{"http"})
//	rt.Transport = client.InProcessTransport(api.Serve(nil))
//
// Requests and responses are still encoded and decoded as HTTP messages, and
// the server binds and validates each request as usual.
//
// The handler runs in its own goroutine and writes the response body to a
// pipe: the client reads each write as soon as the handler makes it, so
// streamed responses work.
//
// The handler's request carries the client's context. That context is
// cancelled when the client closes the response body or when the handler
// returns.
//
// The handler's request has no TLS connection state and its RemoteAddr is
// "127.0.0.1:0". The response writer does not support trailers or
// [http.Hijacker]. A panic in the handler is returned to the client as an
// error.
func InProcessTransport(handler http.Handler) http.RoundTripper {
	return inProcessTransport{handler: handler}
}

type inProcessTransport struct {
	handler http.Handler
}

func (t inProcessTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(req.Context())
	in := serverRequest(ctx, req)

	pr, pw := io.Pipe()
	w := &pipeResponseWriter{header: make(http.Header), body: pw, ready: make(chan struct{})}

	// unblock a handler writing to the pipe when the client gives up
	stop := context.AfterFunc(ctx, func() { _ = pw.CloseWithError(ctx.Err()) })

	go func() {
		defer func() {
			stop()
			cancel()
			_ = in.Body.Close()
		}()
		defer func() {
			if r := recover(); r != nil {
				err := fmt.Errorf("in-process handler panicked: %v", r)
				w.fail(err)
				_ = pw.CloseWithError(err)

				return
			}
			w.WriteHeader(http.StatusOK) // the handler wrote nothing: net/http sends a 200
			_ = pw.Close()
		}()

		t.handler.ServeHTTP(w, in)
	}()

	select {
	case <-w.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	if w.err != nil {
		return nil, w.err
	}

	return &http.Response{
		Status:        fmt.Sprintf("%d %s", w.code, http.StatusText(w.code)),
		StatusCode:    w.code,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        w.sent,
		Body:          &cancelOnClose{ReadCloser: pr, cancel: cancel},
		ContentLength: -1,
		Request:       req,
	}, nil
}

// serverRequest turns an outgoing client request into an incoming server request.
func serverRequest(ctx context.Context, req *http.Request) *http.Request {
	in := req.Clone(ctx)
	in.URL = &url.URL{Path: req.URL.Path, RawPath: req.URL.RawPath, RawQuery: req.URL.RawQuery}
	in.RequestURI = req.URL.RequestURI()
	if in.Host == "" {
		in.Host = req.URL.Host
	}
	in.RemoteAddr = inProcessRemoteAddr
	if in.Body == nil {
		in.Body = http.NoBody
	}

	return in
}

// pipeResponseWriter is the [http.ResponseWriter] given to the handler.
//
// The headers are copied when the status is written: later changes are
// ignored, as with net/http.
type pipeResponseWriter struct {
	header http.Header
	body   *io.PipeWriter
	once   sync.Once
	ready  chan struct{}

	// set once, before ready is closed
	code int
	sent http.Header
	err  error
}

func (w *pipeResponseWriter) Header() http.Header { return w.header }

func (w *pipeResponseWriter) WriteHeader(code int) {
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		return // informational responses are not passed on
	}

	w.once.Do(func() {
		w.code = code
		w.sent = w.header.Clone()
		close(w.ready)
	})
}

func (w *pipeResponseWriter) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)

	return w.body.Write(b)
}

// Flush does nothing: the pipe passes each write to the client at once.
func (w *pipeResponseWriter) Flush() {}

// fail ends the response with an error if no status was written yet.
func (w *pipeResponseWriter) fail(err error) {
	w.once.Do(func() {
		w.err = err
		close(w.ready)
	})
}

// cancelOnClose cancels the handler's context when the client closes the body.
type cancelOnClose struct {
	io.ReadCloser

	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	c.cancel()

	return c.ReadCloser.Close()
}
