// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"path/filepath"
	"testing"

	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"
)

func TestTLSClientAuth_EncryptedKey(t *testing.T) {
	keys := filepath.Join("..", "security", "testdata", "tls-keys")
	opts := TLSClientOptions{
		Certificate: filepath.Join(keys, "cert.pem"),
		Key:         filepath.Join(keys, "default.pem"),
	}

	_, err := TLSClientAuth(opts)
	require.ErrorContains(t, err, "a passphrase is required")

	opts.KeyPassphrase = []byte("throwaway")
	cfg, err := TLSClientAuth(opts)
	require.NoError(t, err)
	assert.Len(t, cfg.Certificates, 1)
}
