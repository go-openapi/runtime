// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

// Package etag compares HTTP entity tags, as defined by RFC 9110.
//
// A server handler calls [Match] to decide between a 200 response and a 304 (Not Modified) without a body.
// The handler computes the entity tag of the resource, for example from a version number or a hash:
//
//	current := `"v42"` // the quotes are part of the entity tag
//	w.Header().Set("ETag", current)
//
//	if etag.Match(r.Header.Get("If-None-Match"), current) {
//		w.WriteHeader(http.StatusNotModified)
//
//		return
//	}
//
// In a Swagger 2.0 specification, declare the If-None-Match header parameter as a string.
// An array with collectionFormat csv would split an entity tag that contains a comma.
//
// The package depends only on the standard library.
package etag
