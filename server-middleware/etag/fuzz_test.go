// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package etag_test

import (
	"testing"

	"github.com/go-openapi/runtime/server-middleware/etag"
)

// FuzzMatch checks properties that hold for any input:
//
//   - the weak prefix of the current tag does not change the result;
//   - a tag that matches "*" is valid, so it matches itself, alone or at the end of a list.
func FuzzMatch(f *testing.F) {
	for _, seed := range [][2]string{
		{`"a"`, `"a"`},
		{`W/"a", "b"`, `"b"`},
		{`"a,b"`, `"a,b"`},
		{`*`, `"a"`},
		{` , "a" ,, `, `W/"a"`},
		{`"a`, `"a`},
		{``, ``},
	} {
		f.Add(seed[0], seed[1])
	}

	f.Fuzz(func(t *testing.T, header, current string) {
		got := etag.Match(header, current)

		if !etag.Match("*", current) {
			if got {
				t.Fatalf("invalid current tag %q matches %q", current, header)
			}

			return
		}

		if len(current) > 0 && current[0] == '"' && etag.Match(header, "W/"+current) != got {
			t.Fatalf("weak prefix on %q changes the match with %q", current, header)
		}

		for _, list := range []string{current, `"other", ` + current} {
			if !etag.Match(list, current) {
				t.Fatalf("tag %q does not match the list %q", current, list)
			}
		}
	})
}
