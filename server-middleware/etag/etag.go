// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package etag

import "strings"

const (
	weakPrefix = "W/"
	whitespace = " \t"
)

// Match reports whether the value of an If-None-Match header matches the current entity tag of a resource.
//
// The header contains either a comma-separated list of entity tags, or "*", which matches any valid current tag.
//
// Tags are compared with the weak comparison of RFC 9110, section 8.8.3.2: W/"a" matches "a".
// Do not use Match for an If-Match header, which requires the strong comparison.
//
// The current tag must include its quotes, and the W/ prefix if it is weak.
// Match returns false if current is empty or malformed.
//
// If the list is malformed, Match considers only the tags found before the error.
func Match(ifNoneMatch, current string) bool {
	want, rest, ok := scan(current)
	if !ok || rest != "" {
		return false
	}

	list := strings.Trim(ifNoneMatch, whitespace)
	if list == "*" {
		return true
	}

	for {
		// The list may contain empty elements.
		list = strings.TrimLeft(list, whitespace+",")

		tag, rest, ok := scan(list)
		if !ok {
			return false
		}

		// A tag followed by anything but a comma is malformed.
		rest = strings.TrimLeft(rest, whitespace)
		if rest != "" && rest[0] != ',' {
			return false
		}

		if tag == want {
			return true
		}

		list = rest
	}
}

// scan reads the entity tag at the start of s.
//
// It returns the tag with its quotes but without the W/ prefix, and the remainder of s.
// It returns false if s does not start with a valid entity tag.
func scan(s string) (tag, rest string, ok bool) {
	s = strings.TrimPrefix(s, weakPrefix)
	if s == "" || s[0] != '"' {
		return "", "", false
	}

	for i := 1; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"':
			return s[:i+1], s[i+1:], true
		case c <= ' ' || c == 0x7f: // control characters and space are not allowed in a tag
			return "", "", false
		}
	}

	return "", "", false
}
