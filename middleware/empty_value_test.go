// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package middleware

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-openapi/runtime"
	"github.com/go-openapi/spec"
	"github.com/go-openapi/strfmt"
	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"
)

const paramKeyAllowEmpty = "allowEmpty"

// emptyValueParams returns query parameters with and without allowEmptyValue.
func emptyValueParams() map[string]spec.Parameter {
	allowEmpty := spec.QueryParam(paramKeyAllowEmpty).Typed(typeString, "").WithDefault("preset").WithMinLength(2)
	allowEmpty.AllowEmptyValue = true

	allowEmptyNumber := spec.QueryParam("allowEmptyNumber").Typed("integer", "int64").WithDefault(int64(7))
	allowEmptyNumber.AllowEmptyValue = true

	plain := spec.QueryParam("plain").Typed(typeString, "").WithDefault("preset")

	return map[string]spec.Parameter{
		paramKeyAllowEmpty: *allowEmpty,
		"allowEmptyNumber": *allowEmptyNumber,
		"plain":            *plain,
	}
}

func TestBindEmptyValueToMap(t *testing.T) {
	binder := NewUntypedRequestBinder(emptyValueParams(), new(spec.Swagger), strfmt.Default)

	for _, tc := range []struct {
		query            string
		allowEmpty       string
		allowEmptyNumber int64
		plain            string
		wantErr          bool
	}{
		{query: "", allowEmpty: "preset", allowEmptyNumber: 7, plain: "preset"},
		// allowEmptyValue: an empty string replaces the default, and skips minLength
		{query: "allowEmpty=", allowEmpty: "", allowEmptyNumber: 7, plain: "preset"},
		{query: "allowEmpty=xyz", allowEmpty: "xyz", allowEmptyNumber: 7, plain: "preset"},
		// a non-empty value still goes through minLength
		{query: "allowEmpty=x", wantErr: true},
		// an empty number has no value to bind: the default stays
		{query: "allowEmptyNumber=", allowEmpty: "preset", allowEmptyNumber: 7, plain: "preset"},
		// without allowEmptyValue, an empty value counts as missing
		{query: "plain=", allowEmpty: "preset", allowEmptyNumber: 7, plain: "preset"},
	} {
		t.Run("?"+tc.query, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/?"+tc.query, nil)
			data := make(map[string]any)
			err := binder.Bind(req, RouteParams(nil), runtime.JSONConsumer(), &data)
			if tc.wantErr {
				require.Error(t, err)

				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.allowEmpty, data[paramKeyAllowEmpty])
			assert.Equal(t, tc.allowEmptyNumber, data["allowEmptyNumber"])
			assert.Equal(t, tc.plain, data["plain"])
		})
	}
}

func TestBindEmptyValueToStruct(t *testing.T) {
	allowEmpty := spec.QueryParam(paramKeyAllowEmpty).Typed(typeString, "")
	allowEmpty.AllowEmptyValue = true
	allowEmptyDefault := spec.QueryParam("allowEmptyDefault").Typed(typeString, "").WithDefault("preset")
	allowEmptyDefault.AllowEmptyValue = true
	plain := spec.QueryParam("plain").Typed(typeString, "")

	binder := NewUntypedRequestBinder(map[string]spec.Parameter{
		"AllowEmpty":        *allowEmpty,
		"AllowEmptyDefault": *allowEmptyDefault,
		"Plain":             *plain,
	}, new(spec.Swagger), strfmt.Default)

	type params struct {
		AllowEmpty        *string
		AllowEmptyDefault string
		Plain             *string
	}

	show := func(p *string) string {
		if p == nil {
			return "<nil>"
		}

		return `"` + *p + `"`
	}

	for _, tc := range []struct {
		query             string
		allowEmpty, plain string
		allowEmptyDefault string
	}{
		{query: "", allowEmpty: "<nil>", allowEmptyDefault: "preset", plain: "<nil>"},
		{query: "allowEmpty=", allowEmpty: `""`, allowEmptyDefault: "preset", plain: "<nil>"},
		{query: "allowEmpty=x", allowEmpty: `"x"`, allowEmptyDefault: "preset", plain: "<nil>"},
		{query: "allowEmptyDefault=", allowEmpty: "<nil>", allowEmptyDefault: "", plain: "<nil>"},
		{query: "plain=", allowEmpty: "<nil>", allowEmptyDefault: "preset", plain: "<nil>"},
	} {
		t.Run("?"+tc.query, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/?"+tc.query, nil)
			var data params
			require.NoError(t, binder.Bind(req, RouteParams(nil), runtime.JSONConsumer(), &data))
			assert.Equal(t, tc.allowEmpty, show(data.AllowEmpty))
			assert.Equal(t, tc.allowEmptyDefault, data.AllowEmptyDefault)
			assert.Equal(t, tc.plain, show(data.Plain))
		})
	}
}

func TestBindEmptyFormValue(t *testing.T) {
	allowEmpty := spec.FormDataParam(paramKeyAllowEmpty).Typed(typeString, "").WithDefault("preset")
	allowEmpty.AllowEmptyValue = true
	plain := spec.FormDataParam("plain").Typed(typeString, "").WithDefault("preset")

	binder := NewUntypedRequestBinder(map[string]spec.Parameter{
		paramKeyAllowEmpty: *allowEmpty,
		"plain":            *plain,
	}, new(spec.Swagger), strfmt.Default)

	for _, tc := range []struct {
		form              url.Values
		allowEmpty, plain string
	}{
		{form: url.Values{}, allowEmpty: "preset", plain: "preset"},
		{form: url.Values{paramKeyAllowEmpty: {""}}, allowEmpty: "", plain: "preset"},
		{form: url.Values{"plain": {""}}, allowEmpty: "preset", plain: "preset"},
	} {
		t.Run(tc.form.Encode(), func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(tc.form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			data := make(map[string]any)
			require.NoError(t, binder.Bind(req, RouteParams(nil), runtime.JSONConsumer(), &data))
			assert.Equal(t, tc.allowEmpty, data[paramKeyAllowEmpty])
			assert.Equal(t, tc.plain, data["plain"])
		})
	}
}
