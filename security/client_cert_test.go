// SPDX-FileCopyrightText: Copyright 2015-2025 go-swagger maintainers
// SPDX-License-Identifier: Apache-2.0

package security

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	stderrors "errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-openapi/testify/v2/assert"
	"github.com/go-openapi/testify/v2/require"
)

type certAndKey struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

// newCert signs a certificate with parent, or with its own key when parent is nil.
func newCert(t *testing.T, subject pkix.Name, parent *certAndKey, configure ...func(*x509.Certificate)) *certAndKey {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      subject,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	for _, apply := range configure {
		apply(template)
	}
	if parent == nil {
		parent = &certAndKey{cert: template, key: key}
	}

	der, err := x509.CreateCertificate(rand.Reader, template, parent.cert, &key.PublicKey, parent.key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	return &certAndKey{cert: cert, key: key}
}

func authority(c *x509.Certificate) {
	c.IsCA = true
	c.BasicConstraintsValid = true
	c.KeyUsage = x509.KeyUsageCertSign
}

func expired(c *x509.Certificate) { c.NotAfter = time.Now().Add(-time.Minute) }

func serverOnly(c *x509.Certificate) { c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth} }

func pool(authorities ...*certAndKey) *x509.CertPool {
	p := x509.NewCertPool()
	for _, a := range authorities {
		p.AddCert(a.cert)
	}

	return p
}

func certHeader(c *certAndKey) string {
	return ":" + base64.StdEncoding.EncodeToString(c.cert.Raw) + ":"
}

func TestClientCertAuth(t *testing.T) {
	var (
		ca           = newCert(t, pkix.Name{CommonName: "ca"}, nil, authority)
		otherCA      = newCert(t, pkix.Name{CommonName: "other"}, nil, authority)
		intermediate = newCert(t, pkix.Name{CommonName: "intermediate"}, ca, authority)
		client       = newCert(t, pkix.Name{CommonName: "client"}, ca)
		deep         = newCert(t, pkix.Name{CommonName: "deep"}, intermediate)
		stranger     = newCert(t, pkix.Name{CommonName: "client"}, otherCA)
		old          = newCert(t, pkix.Name{CommonName: "old"}, ca, expired)
		server       = newCert(t, pkix.Name{CommonName: "server"}, ca, serverOnly)
		proxy        = newCert(t, pkix.Name{CommonName: "proxy"}, ca)

		withCAs    = WithClientCAs(pool(ca))
		withHeader = WithClientCertHeader(func(*http.Request) bool { return true })
		untrusted  = WithClientCertHeader(func(*http.Request) bool { return false })
	)

	connection := func(verified bool, certs ...*certAndKey) *tls.ConnectionState {
		state := &tls.ConnectionState{}
		for _, c := range certs {
			state.PeerCertificates = append(state.PeerCertificates, c.cert)
		}
		if verified {
			state.VerifiedChains = [][]*x509.Certificate{state.PeerCertificates}
		}

		return state
	}

	const (
		rejected   = "rejected"
		clientName = "CN=client"
		deepName   = "CN=deep"
	)
	both := []ClientCertOption{withHeader, withCAs}
	for name, tc := range map[string]struct {
		opts  []ClientCertOption
		tls   *tls.ConnectionState
		cert  []string
		chain []string
		want  string // the subject, rejected, or empty when the scheme does not apply
	}{
		"plain HTTP":                             {},
		"no certificate":                         {tls: connection(false)},
		"verified by TLS":                        {tls: connection(true, client), want: clientName},
		"not verified":                           {tls: connection(false, client), want: rejected},
		"verified by the option":                 {opts: []ClientCertOption{withCAs}, tls: connection(false, client), want: clientName},
		"with an intermediate":                   {opts: []ClientCertOption{withCAs}, tls: connection(false, deep, intermediate), want: deepName},
		"missing intermediate":                   {opts: []ClientCertOption{withCAs}, tls: connection(false, deep), want: rejected},
		"another authority":                      {opts: []ClientCertOption{withCAs}, tls: connection(false, stranger), want: rejected},
		"another authority, sent in the chain":   {opts: []ClientCertOption{withCAs}, tls: connection(false, stranger, otherCA), want: rejected},
		"verified by TLS, refused by the option": {opts: []ClientCertOption{withCAs}, tls: connection(true, stranger), want: rejected},
		"expired":                                {opts: []ClientCertOption{withCAs}, tls: connection(false, old), want: rejected},
		"not for clients":                        {opts: []ClientCertOption{withCAs}, tls: connection(false, server), want: rejected},
		"empty pool":                             {opts: []ClientCertOption{WithClientCAs(pool())}, tls: connection(false, client), want: rejected},

		"header without the option":         {cert: []string{certHeader(client)}},
		"header from a client":              {opts: []ClientCertOption{untrusted}, cert: []string{certHeader(client)}},
		"header from a client with another": {opts: []ClientCertOption{untrusted}, tls: connection(true, deep), cert: []string{certHeader(client)}, want: deepName},
		"header from the proxy":             {opts: []ClientCertOption{withHeader}, cert: []string{certHeader(client)}, want: clientName},
		"proxy with its own certificate":    {opts: []ClientCertOption{withHeader}, tls: connection(true, proxy), cert: []string{certHeader(client)}, want: clientName},
		"proxy without a header":            {opts: []ClientCertOption{withHeader}, tls: connection(true, proxy)},
		"chain without a certificate":       {opts: both, chain: []string{certHeader(intermediate)}},
		"header verified again":             {opts: both, cert: []string{certHeader(client)}, want: clientName},
		"header with a chain":               {opts: both, cert: []string{certHeader(deep)}, chain: []string{certHeader(intermediate)}, want: deepName},
		"header with a chain in a list":     {opts: both, cert: []string{certHeader(deep)}, chain: []string{certHeader(ca) + " , " + certHeader(intermediate)}, want: deepName},
		"header with a chain on two lines":  {opts: both, cert: []string{certHeader(deep)}, chain: []string{certHeader(ca), certHeader(intermediate)}, want: deepName},
		"header without its chain":          {opts: both, cert: []string{certHeader(deep)}, want: rejected},
		"chain with an unknown authority":   {opts: both, cert: []string{certHeader(stranger)}, chain: []string{certHeader(otherCA)}, want: rejected},
		"invalid chain":                     {opts: both, cert: []string{certHeader(client)}, chain: []string{"nope"}, want: rejected},
		"chain ignored without authorities": {opts: []ClientCertOption{withHeader}, cert: []string{certHeader(client)}, chain: []string{"nope"}, want: clientName},
		"two headers":                       {opts: []ClientCertOption{withHeader}, cert: []string{certHeader(client), certHeader(deep)}, want: rejected},
		"two certificates in the header":    {opts: []ClientCertOption{withHeader}, cert: []string{certHeader(client) + ", " + certHeader(deep)}, want: rejected},
		"empty header":                      {opts: []ClientCertOption{withHeader}, cert: []string{""}, want: rejected},
		"one colon":                         {opts: []ClientCertOption{withHeader}, cert: []string{":"}, want: rejected},
		"no colons":                         {opts: []ClientCertOption{withHeader}, cert: []string{base64.StdEncoding.EncodeToString(client.cert.Raw)}, want: rejected},
		"not base64":                        {opts: []ClientCertOption{withHeader}, cert: []string{":%%:"}, want: rejected},
		"not a certificate":                 {opts: []ClientCertOption{withHeader}, cert: []string{":Zm9v:"}, want: rejected},
	} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			r.TLS = tc.tls
			for _, v := range tc.cert {
				r.Header.Add("Client-Cert", v)
			}
			for _, v := range tc.chain {
				r.Header.Add("Client-Cert-Chain", v)
			}

			check := func(t *testing.T, applies bool, principal any, err error) {
				t.Helper()

				switch tc.want {
				case "":
					require.NoError(t, err)
					assert.FalseT(t, applies)
					assert.Nil(t, principal)
				case rejected:
					requireStatus(t, http.StatusUnauthorized, err)
					assert.TrueT(t, applies)
					assert.Nil(t, principal)
				default:
					require.NoError(t, err)
					assert.TrueT(t, applies)
					assert.Equal(t, tc.want, principal)
				}
			}

			applies, principal, err := ClientCertAuth(func(cert *x509.Certificate) (any, error) {
				return CertSubject(cert), nil
			}, tc.opts...).Authenticate(r)
			check(t, applies, principal, err)

			applies, principal, err = ClientCertAuthCtx(CheckClientCert(func(_ context.Context, cert *x509.Certificate) (any, error) {
				return CertSubject(cert), nil
			}), tc.opts...).Authenticate(&ScopedAuthRequest{Request: r})
			check(t, applies, principal, err)
		})
	}
}

// TestClientCertAuth_TLS authenticates over a connection that asks for a certificate but does not verify it.
func TestClientCertAuth_TLS(t *testing.T) {
	ca := newCert(t, pkix.Name{CommonName: "ca"}, nil, authority)
	client := newCert(t, pkix.Name{CommonName: "client"}, ca)
	stranger := newCert(t, pkix.Name{CommonName: "client"}, newCert(t, pkix.Name{CommonName: "other"}, nil, authority))

	auth := ClientCertAuth(func(cert *x509.Certificate) (any, error) { return CertSubject(cert), nil }, WithClientCAs(pool(ca)))
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if applies, _, err := auth.Authenticate(r); !applies || err != nil {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	srv.TLS = &tls.Config{ClientAuth: tls.RequestClientCert, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	for name, tc := range map[string]struct {
		cert *certAndKey
		want int
	}{
		"no certificate":    {want: http.StatusUnauthorized},
		"good":              {cert: client, want: http.StatusOK},
		"another authority": {cert: stranger, want: http.StatusUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			config := &tls.Config{RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12}
			config.RootCAs.AddCert(srv.Certificate())
			if tc.cert != nil {
				config.Certificates = []tls.Certificate{{Certificate: [][]byte{tc.cert.cert.Raw}, PrivateKey: tc.cert.key}}
			}
			transport := &http.Transport{TLSClientConfig: config}
			t.Cleanup(transport.CloseIdleConnections)

			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
			require.NoError(t, err)
			resp, err := (&http.Client{Transport: transport}).Do(req)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			assert.EqualT(t, tc.want, resp.StatusCode)
		})
	}
}

func TestClientCertAuth_Check(t *testing.T) {
	client := newCert(t, pkix.Name{CommonName: "client"}, nil)
	state := &tls.ConnectionState{
		PeerCertificates: []*x509.Certificate{client.cert},
		VerifiedChains:   [][]*x509.Certificate{{client.cert}},
	}
	errDown := stderrors.New("database down")

	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r.TLS = state
	applies, _, err := ClientCertAuth(func(*x509.Certificate) (any, error) { return nil, errDown }).Authenticate(r)
	assert.TrueT(t, applies)
	require.ErrorIs(t, err, errDown)

	type key struct{}
	applies, principal, err := ClientCertAuthCtx(func(ctx context.Context, _ *x509.Certificate) (context.Context, any, error) {
		return context.WithValue(ctx, key{}, "set"), "me", nil
	}).Authenticate(r)
	require.NoError(t, err)
	assert.TrueT(t, applies)
	assert.Equal(t, "me", principal)
	assert.Equal(t, "set", r.Context().Value(key{}))

	applies, _, err = ClientCertAuthCtx(func(context.Context, *x509.Certificate) (context.Context, any, error) {
		return nil, nil, errDown
	}).Authenticate(r)
	assert.TrueT(t, applies)
	require.ErrorIs(t, err, errDown)
	assert.Equal(t, "set", r.Context().Value(key{}))
}

func TestClientCertOptions_Panic(t *testing.T) {
	assert.Panics(t, func() { WithClientCAs(nil) })
	assert.Panics(t, func() { WithClientCertHeader(nil) })
}

func TestCertSubject(t *testing.T) {
	acme := pkix.Name{CommonName: "billing", Organization: []string{"Acme, Inc"}}
	assert.EqualT(t, `CN=billing,O=Acme\, Inc`, CertSubject(newCert(t, acme, nil).cert))
	assert.EqualT(t, `CN=billing,O=Acme\, Inc`, CertSubject(&x509.Certificate{Subject: acme}))
	assert.EqualT(t, "", CertSubject(newCert(t, pkix.Name{}, nil).cert))

	commonName := asn1.ObjectIdentifier{2, 5, 4, 3}
	twice := pkix.Name{ExtraNames: []pkix.AttributeTypeAndValue{{Type: commonName, Value: "guest"}, {Type: commonName, Value: "admin"}}}
	subject := CertSubject(newCert(t, twice, nil).cert)
	assert.StringContainsT(t, subject, "CN=guest")
	assert.StringContainsT(t, subject, "CN=admin")
}

func TestStaticSubjects(t *testing.T) {
	subjects := map[string]*testUser{"CN=billing,O=Acme": {name: principal}}
	check := StaticSubjects(subjects)
	clear(subjects)

	user, err := check(t.Context(), newCert(t, pkix.Name{CommonName: "billing", Organization: []string{"Acme"}}, nil).cert)
	require.NoError(t, err)
	assert.Equal(t, &testUser{name: principal}, user)

	user, err = check(t.Context(), newCert(t, pkix.Name{CommonName: "billing"}, nil).cert)
	requireStatus(t, http.StatusUnauthorized, err)
	assert.Nil(t, user)

	user, err = check(t.Context(), newCert(t, pkix.Name{}, nil).cert)
	requireStatus(t, http.StatusUnauthorized, err)
	assert.Nil(t, user)

	t.Run("with an empty subject in the set", func(t *testing.T) {
		check := StaticSubjects(map[string]string{"": "nobody", "CN=billing": principal})
		for _, subject := range []pkix.Name{{}, {CommonName: "billing"}} {
			user, err := check(t.Context(), newCert(t, subject, nil).cert)
			require.ErrorIs(t, err, errEmptySubject)
			assert.Empty(t, user)
		}
	})

	assert.Nil(t, CheckClientCert[any](nil))
}
