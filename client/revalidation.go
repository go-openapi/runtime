// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/runtime/server-middleware/etag"
	"github.com/go-openapi/strfmt"
)

const (
	headerETag            = "ETag"
	headerLastModified    = "Last-Modified"
	headerIfNoneMatch     = "If-None-Match"
	headerIfModifiedSince = "If-Modified-Since"
)

// ErrNotModified is returned by an operation submitted with [WithRevalidation]
// when the resource has not changed since the response that filled the [Revalidators].
//
// Use [errors.Is] to detect it. It implements [runtime.ClientResponseStatus] with the status code 304.
var ErrNotModified error = notModifiedError{}

// Revalidators identify the version of a resource that the caller holds.
//
// The fields hold the ETag and Last-Modified headers of a response, verbatim:
// an ETag keeps its quotes and its W/ prefix.
type Revalidators struct {
	ETag         string
	LastModified string
}

// WithRevalidation makes a GET operation conditional, with the validators held in v.
//
// The function it returns is a client option: pass it to the operation of a generated client,
// or call it with the [runtime.ClientOperation] before submitting it.
//
// The caller stores the value of the resource together with v, and passes v again to the next call.
// The runtime stores nothing.
//
// The request carries If-None-Match when v.ETag is set, and If-Modified-Since when v.LastModified is set.
// These replace any header of the same name set by the parameters of the operation.
// With an empty v, the request is unchanged.
//
// The submission returns [ErrNotModified], and does not decode any body, in two cases:
//
//   - the server answers 304 (Not Modified) to a request that carried a validator;
//   - the server answers 200 with an ETag that matches v.ETag, with the weak comparison of RFC 9110,
//     or that is identical to v.ETag.
//
// The second case serves servers that ignore If-None-Match.
// Exact equality also covers servers that send ETag values without the quotes required by RFC 9110.
//
// In both cases, the non-empty validators of the response replace those in v.
//
// After a 200 response decoded without error, v holds the validators of that response,
// and a field is empty when the response lacks its header.
// Any other response leaves v unchanged, and goes to the reader of the operation as usual.
//
// The submission fails before sending the request if the operation method is not GET.
// A nil v leaves the operation unchanged.
//
// WithRevalidation writes to v during the submission: do not share v between concurrent calls.
func WithRevalidation(v *Revalidators) func(*runtime.ClientOperation) {
	return func(op *runtime.ClientOperation) {
		if v == nil {
			return
		}

		params, reader := op.Params, op.Reader
		var sent Revalidators

		op.Params = runtime.ClientRequestWriterFunc(func(req runtime.ClientRequest, reg strfmt.Registry) error {
			if !strings.EqualFold(op.Method, http.MethodGet) {
				return fmt.Errorf("revalidation applies to GET operations only, not %s %s", op.Method, op.PathPattern)
			}

			if params != nil {
				if err := params.WriteToRequest(req, reg); err != nil {
					return err
				}
			}

			sent = *v

			return sent.writeTo(req)
		})

		op.Reader = runtime.ClientResponseReaderFunc(func(resp runtime.ClientResponse, consumer runtime.Consumer) (any, error) {
			switch code := resp.Code(); {
			case code == http.StatusNotModified && sent.isSet():
				v.update(resp)

				return nil, ErrNotModified

			case code == http.StatusOK && sent.ETag != "" && sameETag(sent.ETag, resp.GetHeader(headerETag)):
				v.update(resp)

				return nil, ErrNotModified

			case code == http.StatusOK:
				result, err := reader.ReadResponse(resp, consumer)
				if err == nil {
					*v = Revalidators{
						ETag:         resp.GetHeader(headerETag),
						LastModified: resp.GetHeader(headerLastModified),
					}
				}

				return result, err

			default:
				return reader.ReadResponse(resp, consumer)
			}
		})
	}
}

func (v Revalidators) isSet() bool {
	return v.ETag != "" || v.LastModified != ""
}

func (v Revalidators) writeTo(req runtime.ClientRequest) error {
	if v.ETag != "" {
		if err := req.SetHeaderParam(headerIfNoneMatch, v.ETag); err != nil {
			return err
		}
	}

	if v.LastModified != "" {
		return req.SetHeaderParam(headerIfModifiedSince, v.LastModified)
	}

	return nil
}

// sameETag reports whether the received ETag matches the sent one.
//
// It accepts an exact copy of a malformed tag, which [etag.Match] rejects.
func sameETag(sent, received string) bool {
	return received == sent || etag.Match(sent, received)
}

// update copies the non-empty validators of resp into v.
func (v *Revalidators) update(resp runtime.ClientResponse) {
	if tag := resp.GetHeader(headerETag); tag != "" {
		v.ETag = tag
	}

	if date := resp.GetHeader(headerLastModified); date != "" {
		v.LastModified = date
	}
}

// notModifiedError is the type of [ErrNotModified].
type notModifiedError struct{}

var _ runtime.ClientResponseStatus = notModifiedError{}

func (notModifiedError) Error() string        { return "not modified" }
func (notModifiedError) Code() int            { return http.StatusNotModified }
func (notModifiedError) IsSuccess() bool      { return false }
func (notModifiedError) IsRedirect() bool     { return true }
func (notModifiedError) IsClientError() bool  { return false }
func (notModifiedError) IsServerError() bool  { return false }
func (notModifiedError) IsCode(code int) bool { return code == http.StatusNotModified }
