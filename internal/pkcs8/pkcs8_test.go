// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package pkcs8

import (
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"
)

// The test keys hold the same throwaway key, encrypted by OpenSSL 3 with this passphrase.
const passphrase = "throwaway"

func readKey(t testing.TB, name string) []byte {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("..", "..", "security", "testdata", "tls-keys", name+".pem"))
	require.NoError(t, err)
	block, _ := pem.Decode(data)
	require.NotNil(t, block)

	return block.Bytes
}

func TestDecrypt(t *testing.T) {
	want := readKey(t, "plain")

	for _, name := range []string{"default", "aes-128-cbc", "aes-192-cbc", "aes-256-cbc", "sha384", "sha512"} {
		t.Run(name, func(t *testing.T) {
			got, err := Decrypt(readKey(t, name), []byte(passphrase))
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}

	for _, name := range []string{"3des", "sha1", "scrypt", "pbes1"} {
		t.Run("should reject "+name, func(t *testing.T) {
			_, err := Decrypt(readKey(t, "unsupported-"+name), []byte(passphrase))
			require.ErrorIs(t, err, ErrUnsupported)
		})
	}

	t.Run("wrong passphrase", func(t *testing.T) {
		// more than 256 attempts, because a wrong passphrase gives a valid padding once in 256
		der := withIterations(t, readKey(t, "aes-256-cbc"), 1)
		for i := range 2000 {
			_, err := Decrypt(der, []byte{byte(i), byte(i >> 8)})
			require.ErrorIs(t, err, ErrPassphrase)
		}
	})
}

func TestDecrypt_Damaged(t *testing.T) {
	der := readKey(t, "default")

	t.Run("truncated", func(t *testing.T) {
		for i := range der {
			_, err := Decrypt(der[:i], []byte(passphrase))
			require.Error(t, err)
		}
	})

	t.Run("trailing data", func(t *testing.T) {
		_, err := Decrypt(append(append([]byte{}, der...), 0), []byte(passphrase))
		require.ErrorIs(t, err, errFormat)
	})

	t.Run("incomplete blocks", func(t *testing.T) {
		var info encryptedPrivateKeyInfo
		require.NoError(t, unmarshal(der, &info))
		data := info.Data
		for _, size := range []int{0, 1, len(data) - 1} {
			info.Data = data[:size]
			_, err := Decrypt(marshal(t, info), []byte(passphrase))
			require.ErrorIs(t, err, errFormat)
		}
	})

	t.Run("iterations", func(t *testing.T) {
		for _, iterations := range []int{-1, 0, maxIterations + 1} {
			_, err := Decrypt(withIterations(t, der, iterations), []byte(passphrase))
			require.ErrorIs(t, err, errFormat)
		}
	})
}

// withIterations changes the number of iterations of an encrypted key.
func withIterations(t *testing.T, der []byte, iterations int) []byte {
	t.Helper()

	var (
		info   encryptedPrivateKeyInfo
		params pbes2Params
		kdf    pbkdf2Params
	)
	require.NoError(t, unmarshal(der, &info))
	require.NoError(t, unmarshal(info.Algorithm.Parameters.FullBytes, &params))
	require.NoError(t, unmarshal(params.KeyDerivation.Parameters.FullBytes, &kdf))

	kdf.Iterations = iterations
	kdf.PRF = pkix.AlgorithmIdentifier{Algorithm: kdf.PRF.Algorithm}
	params.KeyDerivation.Parameters = asn1.RawValue{FullBytes: marshal(t, kdf)}
	info.Algorithm.Parameters = asn1.RawValue{FullBytes: marshal(t, params)}

	return marshal(t, info)
}

func marshal(t *testing.T, value any) []byte {
	t.Helper()

	der, err := asn1.Marshal(value)
	require.NoError(t, err)

	return der
}

func FuzzDecrypt(f *testing.F) {
	f.Add([]byte{})
	for _, name := range []string{"aes-128-cbc", "sha512", "unsupported-sha1", "unsupported-scrypt"} {
		f.Add(readKey(f, name))
	}

	f.Fuzz(func(_ *testing.T, der []byte) {
		_, _ = Decrypt(der, []byte(passphrase))
	})
}
