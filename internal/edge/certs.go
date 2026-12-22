package edge

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"shearwater/internal/acme"
)

// Issuer obtains a certificate for one host name. *acme.Client implements it.
type Issuer interface {
	Obtain(ctx context.Context, domain string, present func(token, keyAuthorization string) (remove func())) (certPEM, keyPEM []byte, err error)
}

// Certs keeps one certificate per published host: it loads saved ones,
// obtains missing ones, renews them in the last third of their lifetime and
// answers TLS handshakes. Only hosts in the routing table get a certificate,
// so a stranger's TLS server name can never trigger an order.
type Certs struct {
	Dir    string // private directory: <host>.crt and <host>.key
	Issuer Issuer
	Now    func() time.Time

	mu          sync.Mutex
	certs       map[string]*tls.Certificate
	secretCerts map[string]*tls.Certificate
	secretState map[string]*CertState
	tokens      map[string]string // challenge path -> key authorization
	state       map[string]*CertState
	// pending holds a renewed certificate whose validity has not started on
	// this machine's clock yet; the current one is served until it has.
	pending map[string]*pendingCert
}

type pendingCert struct {
	cert *tls.Certificate
	at   time.Time
}

// activation is when a renewed certificate replaces the previous one: half of
// the previous certificate's remaining validity after the new one starts, and
// at most an hour. Until then the previous certificate, which every client
// already accepts, keeps being served. An authority may date a certificate
// ahead of our clock, clients' clocks differ from ours, and a clock that is
// stepped back must not make the certificate in service "not yet valid".
func activation(renewed, previous *x509.Certificate) time.Time {
	return renewed.NotBefore.Add(min(time.Hour, previous.NotAfter.Sub(renewed.NotBefore)/2))
}

// CertState is what `sw edge status` shows for one host.
type CertState struct {
	Ready     bool      `json:"ready"`
	NotAfter  time.Time `json:"notAfter,omitzero"`
	RenewAt   time.Time `json:"renewAt,omitzero"`
	LastError string    `json:"lastError,omitempty"`
	RetryAt   time.Time `json:"retryAt,omitzero"`
	failures  int
}

func (c *Certs) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Certs) init() {
	if c.certs == nil {
		c.certs, c.tokens, c.state = map[string]*tls.Certificate{}, map[string]string{}, map[string]*CertState{}
		c.secretCerts, c.secretState = map[string]*tls.Certificate{}, map[string]*CertState{}
		c.pending = map[string]*pendingCert{}
	}
}

// SetSecretCerts replaces the TLS certificates backed by kubernetes.io/tls
// Secrets referenced from Ingress spec.tls[].secretName. Secret certificates
// take precedence over ACME certificates for the same host and reflect Secret
// updates immediately.
func (c *Certs) SetSecretCerts(certs map[string]*tls.Certificate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.init()
	c.secretCerts = make(map[string]*tls.Certificate, len(certs))
	c.secretState = make(map[string]*CertState, len(certs))
	for host, cert := range certs {
		if cert == nil {
			continue
		}
		c.secretCerts[host] = cert
		st := &CertState{Ready: true}
		if leaf := leafOf(cert); leaf != nil {
			st.NotAfter = leaf.NotAfter
		}
		c.secretState[host] = st
	}
}

// LoadAccountKey reads the ACME account key, creating it on first use.
func LoadAccountKey(path string) (*ecdsa.PrivateKey, error) {
	if data, err := os.ReadFile(path); err == nil {
		block, _ := pem.Decode(data)
		if block == nil {
			return nil, fmt.Errorf("%s is not a PEM key", path)
		}
		return x509.ParseECPrivateKey(block.Bytes)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return key, writePrivate(path, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
}

func writePrivate(path string, data []byte) error {
	// Sync before the rename: a lost ACME account key or a truncated
	// certificate after a power failure costs a new order against rate limits.
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	// Not every file system can sync a directory; the rename itself succeeded.
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// GetCertificate serves TLS handshakes. An unknown or not yet certified host
// fails the handshake instead of receiving another host's certificate.
func (c *Certs) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	host := requestHost(hello.ServerName)
	if cert := c.secretCerts[host]; cert != nil {
		return cert, nil
	}
	if p := c.pending[host]; p != nil && !c.now().Before(p.at) {
		c.certs[host] = p.cert
		delete(c.pending, host)
	}
	if cert := c.certs[host]; cert != nil {
		return cert, nil
	}
	return nil, fmt.Errorf("no certificate for %q", hello.ServerName)
}

// Ready reports whether HTTPS can be served for the host now.
func (c *Certs) Ready(host string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.secretCerts[host] != nil || c.certs[host] != nil
}

// Challenge returns the HTTP-01 response for a request path, if one is active.
func (c *Certs) Challenge(path string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	body, ok := c.tokens[path]
	return body, ok
}

func (c *Certs) present(token, keyAuthorization string) func() {
	path := "/.well-known/acme-challenge/" + token
	c.mu.Lock()
	c.tokens[path] = keyAuthorization
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		delete(c.tokens, path)
		c.mu.Unlock()
	}
}

// States returns a copy of the per-host certificate state.
func (c *Certs) States() map[string]CertState {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]CertState, len(c.state)+len(c.secretState))
	for h, s := range c.state {
		out[h] = *s
	}
	for h, s := range c.secretState {
		out[h] = *s
	}
	return out
}

func leafOf(cert *tls.Certificate) *x509.Certificate {
	if cert.Leaf == nil {
		cert.Leaf, _ = x509.ParseCertificate(cert.Certificate[0])
	}
	return cert.Leaf
}

// renewAt is when the last third of a certificate's lifetime begins.
func renewAt(leaf *x509.Certificate) time.Time {
	return leaf.NotAfter.Add(-leaf.NotAfter.Sub(leaf.NotBefore) / 3)
}

// due reports whether the certificate is missing, unusable for the host, or
// in the last third of its lifetime.
func (c *Certs) due(host string, cert *tls.Certificate) bool {
	if cert == nil {
		return true
	}
	leaf := leafOf(cert)
	if leaf == nil || leaf.VerifyHostname(host) != nil {
		return true
	}
	return !c.now().Before(renewAt(leaf))
}

// Ensure brings certificates in line with the published hosts. It returns
// how long to wait before calling it again. Orders run one at a time; a
// failure backs off per host so a wrong DNS record cannot exhaust the
// authority's rate limits.
func (c *Certs) Ensure(ctx context.Context, hosts []string) time.Duration {
	c.mu.Lock()
	c.init()
	wanted := map[string]bool{}
	for _, h := range hosts {
		wanted[h] = true
	}
	for h := range c.certs {
		if !wanted[h] {
			delete(c.certs, h)
		}
	}
	for h := range c.state {
		if !wanted[h] {
			delete(c.state, h)
		}
	}
	for h := range c.pending {
		if !wanted[h] {
			delete(c.pending, h)
		}
	}
	c.mu.Unlock()
	if c.Issuer == nil {
		return 12 * time.Hour
	}
	next := 12 * time.Hour
	for _, host := range hosts {
		if ctx.Err() != nil {
			break
		}
		c.mu.Lock()
		st := c.state[host]
		if st == nil {
			st = &CertState{}
			c.state[host] = st
		}
		var cert *tls.Certificate
		if p := c.pending[host]; p != nil {
			if !c.now().Before(p.at) {
				c.certs[host] = p.cert
				delete(c.pending, host)
			} else {
				cert = p.cert // already renewed; it only waits for its start time
			}
		}
		if cert == nil {
			cert = c.certs[host]
		}
		c.mu.Unlock()
		if cert == nil {
			if loaded, err := tls.LoadX509KeyPair(filepath.Join(c.Dir, host+".crt"), filepath.Join(c.Dir, host+".key")); err == nil {
				if leaf := leafOf(&loaded); leaf != nil && leaf.VerifyHostname(host) == nil && c.now().Before(leaf.NotAfter) {
					cert = &loaded
					c.install(host, cert, st)
				}
			}
		}
		if !c.due(host, cert) {
			// Come back when this certificate enters its renewal window; a
			// short-lived certificate must not wait for the 12-hour check.
			next = min(next, renewAt(leafOf(cert)).Sub(c.now()))
			continue
		}
		if wait := st.RetryAt.Sub(c.now()); wait > 0 {
			next = min(next, wait)
			continue
		}
		certPEM, keyPEM, err := c.Issuer.Obtain(ctx, host, c.present)
		if err == nil {
			var pair tls.Certificate
			if pair, err = tls.X509KeyPair(certPEM, keyPEM); err == nil {
				if err = os.MkdirAll(c.Dir, 0o700); err == nil {
					if err = writePrivate(filepath.Join(c.Dir, host+".key"), keyPEM); err == nil {
						err = writePrivate(filepath.Join(c.Dir, host+".crt"), certPEM)
					}
				}
				if err == nil {
					c.install(host, &pair, st)
					next = min(next, renewAt(leafOf(&pair)).Sub(c.now()))
					continue
				}
			}
		}
		c.mu.Lock()
		st.failures++
		backoff := min(10*time.Minute<<min(st.failures-1, 7), 12*time.Hour)
		st.LastError, st.RetryAt = err.Error(), c.now().Add(backoff)
		c.mu.Unlock()
		next = min(next, backoff)
	}
	// An authority that issues certificates already inside their renewal
	// window must not turn this into a busy loop.
	return max(next, 5*time.Second)
}

func (c *Certs) install(host string, cert *tls.Certificate, st *CertState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Serve the previous certificate until the renewed one's activation time,
	// when there is a previous one that is still good for this host.
	serveNow := true
	if old := c.certs[host]; old != nil && leafOf(old) != nil && leafOf(old).VerifyHostname(host) == nil {
		if start := activation(leafOf(cert), leafOf(old)); c.now().Before(start) && leafOf(old).NotAfter.After(start) {
			c.pending[host] = &pendingCert{cert, start}
			serveNow = false
		}
	}
	if serveNow {
		c.certs[host] = cert
		delete(c.pending, host)
	}
	st.Ready, st.NotAfter, st.RenewAt = true, leafOf(cert).NotAfter, renewAt(leafOf(cert))
	st.LastError, st.RetryAt, st.failures = "", time.Time{}, 0
}

var _ Issuer = (*acme.Client)(nil)
