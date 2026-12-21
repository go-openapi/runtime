// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"testing"

	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"
)

func TestScenario(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		get      getFunc
		statuses []int
	}{
		{
			name:     "declared in the spec",
			get:      getDeclared,
			statuses: []int{http.StatusOK, http.StatusNotModified, http.StatusOK},
		},
		{
			name:     "WithRevalidation",
			get:      getWithOption,
			statuses: []int{http.StatusOK, http.StatusNotModified, http.StatusOK},
		},
		{
			name:     "custom option, server always sends the body",
			get:      getLegacy,
			statuses: []int{http.StatusOK, http.StatusOK, http.StatusOK},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			statuses, prices, err := scenario(t.Context(), tc.get)
			require.NoError(t, err)

			assert.Equal(t, tc.statuses, statuses)
			assert.Equal(t, []float64{initialPrice, initialPrice, newPrice}, prices)
		})
	}
}
