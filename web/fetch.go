// Package web retrieves bounded, explicitly authorized public HTTP documents.
package web

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var (
	ErrConfig      = errors.New("invalid retrieval configuration")
	ErrDestination = errors.New("retrieval destination refused")
	ErrPolicy      = errors.New("retrieval not authorized")
	ErrLimit       = errors.New("retrieval limit exceeded")
	ErrTransport   = errors.New("retrieval transport failed")
	ErrResponse    = errors.New("invalid or incomplete HTTP response")
	ErrStatus      = errors.New("HTTP response status not admitted")
)

type Limits struct {
	HTTPAttempts, Connections, Redirects    int
	HeaderBytes, EncodedBytes, DecodedBytes int64
	Timeout                                 time.Duration
}

// Target is the canonical URL and exact request target assessed before each hop.
type Target struct{ Purpose, URL, Scheme, Host, RequestTarget string }

type Config struct {
	Purpose   string
	Authorize func(context.Context, Target) bool
	AllowHTTP bool
	TrustPEM  []byte // Optional explicit replacement roots; TLS identity is always verified.
	Limits    Limits
}

type Retriever struct {
	cfg   Config
	roots *x509.CertPool
}

func New(c Config) (*Retriever, error) {
	l := c.Limits
	if c.Purpose == "" || c.Authorize == nil || l.HTTPAttempts <= 0 || l.Connections <= 0 || l.Redirects < 0 ||
		l.HeaderBytes <= 0 || l.EncodedBytes <= 0 || l.EncodedBytes >= 1<<63-1 || l.DecodedBytes <= 0 || l.DecodedBytes >= 1<<63-1 || l.Timeout <= 0 {
		return nil, ErrConfig
	}
	var roots *x509.CertPool
	if len(c.TrustPEM) > 0 {
		roots = x509.NewCertPool()
		if !roots.AppendCertsFromPEM(c.TrustPEM) {
			return nil, ErrConfig
		}
	}
	c.TrustPEM = nil
	return &Retriever{c, roots}, nil
}

type Artifact struct {
	Bytes                                            []byte
	RequestedURL, EffectiveURL                       string
	Acquired                                         time.Time
	Digest                                           string // SHA-256 of Bytes.
	EncodedSize, DecodedSize                         int64
	Status                                           int
	ContentType, ContentEncoding, ETag, LastModified string
	Peer                                             netip.Addr
}

type Attempt struct {
	URL                                                 string
	PolicyAllowed                                       bool
	ConnectionAttempted, RequestStarted, RequestWritten bool
	Destination, Peer                                   netip.Addr
	Status                                              int
	Err                                                 error
}

type Receipt struct {
	Started                   time.Time
	Duration                  time.Duration
	HTTPAttempts, Connections int
	Hops                      []Attempt
	Err                       error
}

// Fetch returns no artifact on refusal, incomplete framing, or failure.
func (r *Retriever) Fetch(ctx context.Context, raw string) (artifact *Artifact, receipt Receipt, err error) {
	receipt.Started = time.Now()
	defer func() { receipt.Duration = time.Since(receipt.Started); receipt.Err = err }()
	if r == nil || r.cfg.Authorize == nil {
		return nil, receipt, ErrConfig
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.Limits.Timeout)
	defer cancel()
	u, err := parse(raw)
	if err != nil {
		return nil, receipt, err
	}
	u, err = canonical(u)
	if err != nil {
		return nil, receipt, err
	}
	first := u.String()
	for hops := 0; ; hops++ {
		if err = ctx.Err(); err != nil {
			return nil, receipt, err
		}
		if receipt.HTTPAttempts >= r.cfg.Limits.HTTPAttempts || receipt.Connections >= r.cfg.Limits.Connections {
			return nil, receipt, ErrLimit
		}
		a := Attempt{URL: u.String()}
		artifact, next, err := r.hop(ctx, u, first, &receipt, &a, hops)
		if c := ctx.Err(); c != nil {
			err, artifact = c, nil
		} else if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
			// A transport can return at the deadline before the context's
			// timer callback has run.
			err, artifact = context.DeadlineExceeded, nil
		}
		a.Err = err
		receipt.Hops = append(receipt.Hops, a)
		if err != nil || next == nil {
			return artifact, receipt, err
		}
		u = next
	}
}

var resolver = &net.Resolver{PreferGo: true, StrictErrors: true}

func resolve(ctx context.Context, host string) (netip.Addr, error) {
	if addr, e := netip.ParseAddr(host); e == nil {
		if !public(addr) {
			return netip.Addr{}, ErrDestination
		}
		return addr.Unmap(), nil
	}
	addresses, err := resolver.LookupNetIP(ctx, "ip", host+".")
	if err != nil || len(addresses) == 0 {
		return netip.Addr{}, ErrDestination
	}
	for _, addr := range addresses {
		if !public(addr) {
			return netip.Addr{}, ErrDestination
		}
	}
	return addresses[0].Unmap(), nil
}

func (r *Retriever) hop(ctx context.Context, u *url.URL, first string, receipt *Receipt, a *Attempt, redirects int) (*Artifact, *url.URL, error) {
	if u.Scheme == "http" && !r.cfg.AllowHTTP || !r.cfg.Authorize(ctx, Target{r.cfg.Purpose, u.String(), u.Scheme, u.Host, u.RequestURI()}) {
		return nil, nil, ErrPolicy
	}
	a.PolicyAllowed = true
	addr, err := resolve(ctx, u.Hostname())
	if err != nil {
		return nil, nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, nil, err
	}
	a.Destination = addr
	port := u.Port()
	if port == "" {
		port = defaultPort(u.Scheme)
	}
	receipt.Connections++
	a.ConnectionAttempted = true
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(addr.String(), port))
	if err != nil {
		return nil, nil, ErrTransport
	}
	// One context owns the deadline and the connection lifetime. A separate
	// socket deadline could fail reads before the context reports expiry.
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	var resp *http.Response
	defer func() {
		stop()
		raw.Close()
		if resp != nil {
			resp.Body.Close()
		}
	}()
	peer, err := netip.ParseAddrPort(raw.RemoteAddr().String())
	if err != nil || peer.Addr().Unmap() != addr {
		return nil, nil, ErrDestination
	}
	a.Peer = peer.Addr().Unmap()
	var conn net.Conn = raw
	if u.Scheme == "https" {
		t := tls.Client(raw, &tls.Config{ServerName: u.Hostname(), RootCAs: r.roots, MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}})
		if err := t.HandshakeContext(ctx); err != nil {
			return nil, nil, ErrTransport
		}
		conn = t
	}
	if err = ctx.Err(); err != nil {
		return nil, nil, err
	}
	req := &http.Request{Method: http.MethodGet, URL: u, Host: u.Host, Close: true, Header: http.Header{"Accept-Encoding": {"gzip, identity"}}}
	receipt.HTTPAttempts++
	a.RequestStarted = true
	if err = req.Write(conn); err != nil {
		return nil, nil, ErrTransport
	}
	a.RequestWritten = true
	br := bufio.NewReader(conn)
	headers, err := readHeader(br, r.cfg.Limits.HeaderBytes)
	if err != nil {
		return nil, nil, err
	}
	resp, err = http.ReadResponse(bufio.NewReader(io.MultiReader(bytes.NewReader(headers), br)), req)
	if err != nil || resp.Proto != "HTTP/1.1" {
		return nil, nil, ErrResponse
	}
	a.Status = resp.StatusCode
	switch resp.StatusCode {
	case 301, 302, 303, 307, 308:
		if r.cfg.Limits.Redirects == 0 {
			return nil, nil, ErrPolicy
		}
		if redirects >= r.cfg.Limits.Redirects {
			return nil, nil, ErrLimit
		}
		locations := resp.Header.Values("Location")
		if len(locations) != 1 || locations[0] == "" {
			return nil, nil, ErrResponse
		}
		ref, err := parse(locations[0])
		if err != nil {
			return nil, nil, err
		}
		next, err := canonical(u.ResolveReference(ref))
		if err != nil {
			return nil, nil, err
		}
		if u.Scheme == "https" && next.Scheme != "https" {
			return nil, nil, ErrPolicy
		}
		return nil, next, nil
	case 200:
	default:
		return nil, nil, ErrStatus
	}
	enc := "identity"
	if h := resp.Header.Values("Content-Encoding"); len(h) > 0 {
		if len(h) != 1 {
			return nil, nil, ErrResponse
		}
		enc = strings.ToLower(strings.TrimSpace(h[0]))
		if enc != "gzip" && enc != "identity" {
			return nil, nil, ErrResponse
		}
	}
	l := r.cfg.Limits
	if resp.ContentLength > l.EncodedBytes || enc == "identity" && resp.ContentLength > l.DecodedBytes {
		return nil, nil, ErrLimit
	}
	cap := l.EncodedBytes
	if enc == "identity" {
		cap = min(cap, l.DecodedBytes)
	}
	body, err := readBounded(ctx, resp.Body, cap)
	if err != nil {
		return nil, nil, err
	}
	size := len(body)
	if enc == "gzip" {
		source := bytes.NewReader(body)
		zip, err := gzip.NewReader(source)
		if err != nil {
			return nil, nil, ErrResponse
		}
		zip.Multistream(false)
		body, err = readBounded(ctx, zip, l.DecodedBytes)
		zip.Close()
		if err != nil {
			return nil, nil, err
		}
		if source.Len() != 0 {
			return nil, nil, ErrResponse
		}
	}
	sum := sha256.Sum256(body)
	return &Artifact{Bytes: body, RequestedURL: first, EffectiveURL: u.String(), Acquired: time.Now(), Digest: hex.EncodeToString(sum[:]),
		EncodedSize: int64(size), DecodedSize: int64(len(body)), Status: a.Status, ContentType: resp.Header.Get("Content-Type"), ContentEncoding: enc,
		ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified"), Peer: a.Peer}, nil, nil
}

// Count only the actual HTTP status/header block, not buffered body bytes.
func readHeader(br *bufio.Reader, cap int64) ([]byte, error) {
	var out []byte
	var continued bool
	for {
		segment, err := br.ReadSlice('\n')
		if int64(len(segment)) > cap-int64(len(out)) {
			return nil, ErrLimit
		}
		out = append(out, segment...)
		if err == bufio.ErrBufferFull {
			continued = true
			continue
		}
		if err != nil || len(out) < 2 || out[len(out)-2] != '\r' {
			return nil, ErrResponse
		}
		if !continued && string(segment) == "\r\n" {
			return out, nil
		}
		continued = false
	}
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.r.Read(p)
}
func readBounded(ctx context.Context, read io.Reader, cap int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(contextReader{ctx, read}, cap+1))
	if int64(len(b)) > cap {
		return nil, ErrLimit
	}
	if err != nil {
		return nil, ErrResponse
	}
	return b, nil
}
