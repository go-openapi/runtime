// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package security

import (
	"crypto/tls"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-openapi/runtime/internal/pkcs8"
	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"
)

// The keys in testdata/tls-keys hold the same throwaway key, encrypted by OpenSSL 3 with this passphrase.
const keyPassphrase = "throwaway"

func keyFile(name string) string { return filepath.Join("testdata", "tls-keys", name+".pem") }

func TestLoadX509KeyPair(t *testing.T) {
	cert := keyFile("cert")
	want, err := tls.LoadX509KeyPair(cert, keyFile("plain"))
	require.NoError(t, err)

	for _, name := range []string{"default", "aes-128-cbc", "aes-192-cbc", "aes-256-cbc", "sha384", "sha512"} {
		t.Run(name, func(t *testing.T) {
			got, err := LoadX509KeyPair(cert, keyFile(name), []byte(keyPassphrase))
			require.NoError(t, err)
			assert.Equal(t, want, got)

			_, err = LoadX509KeyPair(cert, keyFile(name), []byte("wrong"))
			require.ErrorIs(t, err, pkcs8.ErrPassphrase)

			_, err = LoadX509KeyPair(cert, keyFile(name), nil)
			require.ErrorIs(t, err, errKeyPassphraseRequired)
		})
	}

	t.Run("without encryption", func(t *testing.T) {
		for _, passphrase := range []string{"", keyPassphrase} {
			got, err := LoadX509KeyPair(cert, keyFile("plain"), []byte(passphrase))
			require.NoError(t, err)
			assert.Equal(t, want, got)
		}
	})

	for name, reason := range map[string]string{
		"3des": "cipher 1.2.840.113549.3.7", "sha1": "HMAC-SHA1", "scrypt": "key derivation", "pbes1": "algorithm", "traditional": "old PEM encryption",
	} {
		t.Run("should reject "+name, func(t *testing.T) {
			_, err := LoadX509KeyPair(cert, keyFile("unsupported-"+name), []byte(keyPassphrase))
			require.ErrorIs(t, err, pkcs8.ErrUnsupported)
			require.ErrorContains(t, err, reason)
			require.ErrorContains(t, err, "openssl pkcs8 -topk8")
		})
	}

	t.Run("missing files", func(t *testing.T) {
		_, err := LoadX509KeyPair(keyFile("nope"), keyFile("plain"), nil)
		require.ErrorIs(t, err, os.ErrNotExist)
		_, err = LoadX509KeyPair(cert, keyFile("nope"), nil)
		require.ErrorIs(t, err, os.ErrNotExist)
	})
}

func TestX509KeyPair(t *testing.T) {
	read := func(name string) []byte {
		data, err := os.ReadFile(keyFile(name))
		require.NoError(t, err)

		return data
	}
	cert, key := read("cert"), read("default")

	t.Run("certificate and key in the same data", func(t *testing.T) {
		both := append(append([]byte{}, cert...), key...)
		_, err := X509KeyPair(both, both, []byte(keyPassphrase))
		require.NoError(t, err)
	})

	t.Run("no key", func(t *testing.T) {
		_, err := X509KeyPair(cert, cert, []byte(keyPassphrase))
		require.ErrorContains(t, err, "found a certificate rather than a key")
		_, err = X509KeyPair(cert, nil, nil)
		require.Error(t, err)
	})
}
