// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package mediatype

import (
	"cmp"
	"strings"
)

// Set is a list of media types — typically the parsed value of an Accept
// header, or a list of server-side offers.
type Set []MediaType

// ParseAccept parses a comma-separated list of media types, as found in
// the Accept, Accept-Charset (etc.) HTTP headers. Malformed entries are
// skipped silently — be liberal in what you accept.
//
// An empty input returns nil.
func ParseAccept(s string) Set {
	parts := splitTopLevel(s)
	if len(parts) == 0 {
		return nil
	}
	out := make(Set, 0, len(parts))
	for _, p := range parts {
		mt, err := Parse(p)
		if err != nil {
			continue
		}
		out = append(out, mt)
	}

	return out
}

// BestMatch picks the offer most acceptable to the receiver's Accept
// entries.
//
// The most specific Accept entry that matches an offer sets the
// q-value of that offer (RFC 9110 §12.5.1). With
// "text/plain;q=0.1, */*;q=0.9", text/plain gets 0.1 and any other
// type gets 0.9. When several entries match the same offer,
// BestMatch picks one by:
//
//   - highest [MediaType.Specificity];
//   - then strongest [MatchKind] (MatchExact beats MatchAlias beats
//     MatchSuffix);
//   - then most parameters;
//   - then highest q-value.
//
// An offer whose entry has q=0 is not acceptable (RFC 9110 §12.4.2).
// BestMatch ranks the remaining offers by:
//
//   - highest q-value;
//   - then highest specificity of the entry;
//   - then strongest match kind;
//   - then earliest position in offered.
//
// An entry with parameters also matches an offer that lacks them, but
// an entry for the bare type takes precedence over it. With q=0, such
// an entry only excludes offers that carry its parameters.
//
// MatchSuffix results are only counted when [AllowSuffix] is passed.
// Returns ok=false if no offer is acceptable.
func (s Set) BestMatch(offered Set, opts ...MatchOption) (best MediaType, ok bool) {
	o := applyMatchOptions(opts)
	var (
		bestEntry MediaType
		bestKind  MatchKind
	)
	for _, offer := range offered {
		entry, kind := s.governingEntry(offer, o)
		if kind == MatchNone || entry.Q == 0 {
			continue
		}
		rank := cmp.Or(
			cmp.Compare(entry.Q, bestEntry.Q),
			cmp.Compare(entry.Specificity(), bestEntry.Specificity()),
			cmp.Compare(kind, bestKind),
		)
		if !ok || rank > 0 {
			best, ok = offer, true
			bestEntry, bestKind = entry, kind
		}
	}

	return best, ok
}

// governingEntry returns the entry of s that sets the q-value of
// offer, and how offer matches it. The kind is [MatchNone] when no
// entry applies.
//
// See [Set.BestMatch] for the precedence rules.
func (s Set) governingEntry(offer MediaType, o matchOptions) (governing MediaType, governingKind MatchKind) {
	var governingSpec, governingParams int
	for _, entry := range s {
		kind := offer.Match(entry)
		if kind == MatchNone || (kind == MatchSuffix && !o.allowSuffix) {
			continue
		}
		spec, params := entry.Specificity(), len(entry.Params)
		if !hasParams(offer, entry.Params) {
			// Match is lenient here: the offer lacks the entry's parameters.
			// The client rejected only the parameterised form, so q=0 does not apply.
			if entry.Q == 0 {
				continue
			}
			// Rank the entry just below the same entry without parameters.
			spec, params = min(spec, SpecificityExact), -1
		}
		precedence := cmp.Or(
			cmp.Compare(spec, governingSpec),
			cmp.Compare(kind, governingKind),
			cmp.Compare(params, governingParams),
			cmp.Compare(entry.Q, governing.Q),
		)
		if governingKind == MatchNone || precedence > 0 {
			governing, governingKind = entry, kind
			governingSpec, governingParams = spec, params
		}
	}

	return governing, governingKind
}

// hasParams reports whether m carries every parameter in want.
func hasParams(m MediaType, want map[string]string) bool {
	for k, v := range want {
		if got, ok := m.Params[k]; !ok || !strings.EqualFold(got, v) {
			return false
		}
	}
	return true
}

// splitTopLevel splits s on top-level commas, respecting double-quoted
// strings (RFC 7230 §3.2.6 — quoted-string).
func splitTopLevel(s string) []string {
	if strings.IndexByte(s, ',') < 0 {
		if t := strings.TrimSpace(s); t != "" {
			return []string{t}
		}
		return nil
	}
	var out []string
	start := 0
	inQuote := false
	escape := false
	for i := range len(s) {
		c := s[i]
		switch {
		case escape:
			escape = false
		case inQuote && c == '\\':
			escape = true
		case c == '"':
			inQuote = !inQuote
		case c == ',' && !inQuote:
			if t := strings.TrimSpace(s[start:i]); t != "" {
				out = append(out, t)
			}
			start = i + 1
		}
	}
	if t := strings.TrimSpace(s[start:]); t != "" {
		out = append(out, t)
	}

	return out
}
