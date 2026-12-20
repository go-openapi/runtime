// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package etag_test

import (
	"testing"

	"github.com/go-openapi/runtime/server-middleware/etag"
	"github.com/go-openapi/testify/v2/assert"
)

func TestMatch(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		header  string
		current string
		want    bool
	}{
		{name: "same strong tag", header: `"a"`, current: `"a"`, want: true},
		{name: "different tag", header: `"a"`, current: `"b"`},
		{name: "case differs", header: `"a"`, current: `"A"`},
		{name: "empty tag", header: `""`, current: `""`, want: true},
		{name: "obs-text", header: "\"\xe9\"", current: "\"\xe9\"", want: true},

		{name: "weak header", header: `W/"a"`, current: `"a"`, want: true},
		{name: "weak current", header: `"a"`, current: `W/"a"`, want: true},
		{name: "both weak", header: `W/"a"`, current: `W/"a"`, want: true},
		{name: "lower case weak prefix", header: `w/"a"`, current: `"a"`},

		{name: "first in list", header: `"a", "b"`, current: `"a"`, want: true},
		{name: "last in list", header: `"a", W/"b"`, current: `"b"`, want: true},
		{name: "not in list", header: `"a", "b"`, current: `"c"`},
		{name: "list without spaces", header: `"a","b"`, current: `"b"`, want: true},
		{name: "empty list elements", header: " ,\t, \"a\" ,, \"b\" , ", current: `"b"`, want: true},
		{name: "comma inside a tag", header: `"a,b"`, current: `"a,b"`, want: true},
		{name: "comma inside a tag does not split it", header: `"a,b"`, current: `"a"`},

		{name: "star", header: `*`, current: `"a"`, want: true},
		{name: "star with spaces", header: ` * `, current: `"a"`, want: true},
		{name: "star without a current tag", header: `*`, current: ``},
		{name: "star with a malformed current tag", header: `*`, current: `a`},
		{name: "star in a list", header: `*, "a"`, current: `"a"`},
		{name: "quoted star is a tag", header: `"*"`, current: `"a"`},

		{name: "no header", header: ``, current: `"a"`},
		{name: "only separators", header: ` , `, current: `"a"`},
		{name: "no current tag", header: `"a"`, current: ``},
		{name: "unquoted current tag", header: `"a"`, current: `a`},
		{name: "several current tags", header: `"a"`, current: `"a", "b"`},

		{name: "unquoted header", header: `a`, current: `"a"`},
		{name: "unterminated tag", header: `"a`, current: `"a"`},
		{name: "space inside a tag", header: `"a b"`, current: `"a b"`},
		{name: "control character inside a tag", header: "\"a\x7f\"", current: "\"a\x7f\""},
		{name: "missing comma", header: `"a" "b"`, current: `"a"`},
		{name: "match before the error", header: `"a", b`, current: `"a"`, want: true},
		{name: "match after the error", header: `b, "a"`, current: `"a"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.EqualT(t, tc.want, etag.Match(tc.header, tc.current))
		})
	}
}
