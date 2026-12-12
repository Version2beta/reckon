// Package wire contains the shared HTTP mechanics, not provider protocols.
package wire

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/internal/jsonvalue"
	"github.com/Version2beta/reckon/internal/protect"
)

const Limit = 8 << 20

var ErrProtocol = errors.New("invalid or unsupported provider response")

type Client struct {
	http                  *http.Client
	url                   string
	key                   string
	anthropic             bool
	protected             bool
	organization, project string
}

func New(url, key string, anthropic bool, tr http.RoundTripper) (*Client, error) {
	if key == "" || strings.IndexFunc(key, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
		return nil, errors.New("missing or invalid explicit API key")
	}
	if tr == nil {
		tr = &http.Transport{ForceAttemptHTTP2: true, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second, MaxResponseHeaderBytes: 1 << 20}
	}
	return &Client{http: &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, url: url, key: key, anthropic: anthropic}, nil
}

// NewProtected fixes the transport, recipient and credentials before any
// payload callback can run. There is no custom RoundTripper or proxy path.
func NewProtected(endpoint, key string, anthropic bool, fixture *reckon.ProviderFixture) (*Client, string, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if fixture != nil {
		u, err := url.Parse(fixture.Endpoint)
		want, _ := url.Parse(endpoint)
		if err != nil || u.Scheme != "https" || !strings.HasSuffix(u.Hostname(), ".test") || u.User != nil ||
			u.EscapedPath() != want.Path || u.RawQuery != "" || u.ForceQuery || strings.Contains(fixture.Endpoint, "#") {
			return nil, "", reckon.ErrProtection
		}
		cfg.RootCAs = x509.NewCertPool()
		if !cfg.RootCAs.AppendCertsFromPEM(fixture.TrustPEM) {
			return nil, "", reckon.ErrProtection
		}
		endpoint = u.String()
	}
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	c, err := New(endpoint, key, anthropic, &http.Transport{DisableKeepAlives: true, DisableCompression: true,
		TLSClientConfig: cfg, Protocols: protocols, MaxResponseHeaderBytes: 1 << 20})
	if err != nil {
		return nil, "", err
	}
	c.protected = true
	return c, endpoint, nil
}

func (c *Client) Protected() bool { return c.protected }

// OpenAIAccount sets explicit routing headers before a client is published.
func (c *Client) OpenAIAccount(organization, project string) {
	c.organization, c.project = organization, project
}

// The protected transport inherits cancellation, not caller-supplied trace
// hooks (which could otherwise observe the credential headers).
type transportContext struct{ context.Context }

func (transportContext) Value(any) any { return nil }

func (c *Client) Post(ctx context.Context, body any, stream bool) (io.ReadCloser, string, error) {
	return c.PostObserved(ctx, body, stream, nil)
}

func (c *Client) PostObserved(ctx context.Context, body any, stream bool, delivery *reckon.Delivery) (io.ReadCloser, string, error) {
	op := protect.From(ctx)
	if c.protected != (op != nil) || c.protected && stream {
		return nil, "", reckon.ErrProtection
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, "", fmt.Errorf("%w: invalid request encoding", reckon.ErrNotSent)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(b))
	if err != nil {
		return nil, "", reckon.ErrNotSent
	}
	if err := ctx.Err(); err != nil {
		return nil, "", errors.Join(reckon.ErrNotSent, err)
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	if op != nil {
		req.Header.Set("Accept-Encoding", "identity")
		if err := op.Admit(ctx, b); err != nil {
			return nil, "", err
		}
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
	}
	if c.anthropic {
		req.Header.Set("x-api-key", c.key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+c.key)
		if c.organization != "" {
			req.Header.Set("OpenAI-Organization", c.organization)
		}
		if c.project != "" {
			req.Header.Set("OpenAI-Project", c.project)
		}
	}
	var written atomic.Bool
	if delivery != nil {
		delivery.Started = true
		defer func() { delivery.Written = written.Load() }()
	}
	if op != nil {
		// This is local transmission evidence; only a received header is
		// acknowledgement, and neither observation establishes execution.
		req = req.WithContext(httptrace.WithClientTrace(transportContext{ctx}, &httptrace.ClientTrace{
			WroteRequest: func(info httptrace.WroteRequestInfo) {
				op.Written.Store(info.Err == nil)
				written.Store(info.Err == nil)
			},
		}))
		op.Started = true
	} else if delivery != nil {
		req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			WroteRequest: func(info httptrace.WroteRequestInfo) { written.Store(info.Err == nil) },
		}))
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", errors.New("provider transport failed; delivery and usage may be unknown")
	}
	if op != nil {
		op.Acknowledged = true
	}
	if delivery != nil {
		delivery.Acknowledged, delivery.HTTPStatus = true, res.StatusCode
	}
	id := res.Header.Get("Request-Id")
	if !c.anthropic {
		id = res.Header.Get("X-Request-Id")
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, id, &reckon.HTTPError{Status: res.StatusCode}
	}
	if op != nil {
		enc := res.Header.Values("Content-Encoding")
		if len(enc) > 1 || len(enc) == 1 && !strings.EqualFold(strings.TrimSpace(enc[0]), "identity") {
			res.Body.Close()
			return nil, id, ErrProtocol
		}
		if res.ContentLength > op.ResponseBytes {
			res.Body.Close()
			return nil, id, reckon.ErrWireLimit
		}
	}
	if stream {
		media, _, e := mime.ParseMediaType(res.Header.Get("Content-Type"))
		if e != nil || media != "text/event-stream" {
			res.Body.Close()
			return nil, id, ErrProtocol
		}
	}
	return res.Body, id, nil
}

// Usage drops invalid counts and represents wholly unreported consumption as nil.
func Usage(u reckon.Usage) *reckon.Usage {
	for _, n := range []**int64{&u.Input, &u.Output, &u.CacheRead, &u.CacheWrite, &u.Reasoning} {
		if *n != nil && **n < 0 {
			*n = nil
		}
	}
	if u.Input == nil && u.Output == nil && u.CacheRead == nil && u.CacheWrite == nil && u.Reasoning == nil {
		return nil
	}
	return &u
}

func ReadJSON(ctx context.Context, body io.Reader, dst any) error {
	limit := int64(Limit)
	op := protect.From(ctx)
	if op != nil {
		limit = op.ResponseBytes
	}
	b, e := io.ReadAll(io.LimitReader(body, limit+1))
	if int64(len(b)) > limit && op != nil {
		return reckon.ErrWireLimit
	}
	if e != nil || int64(len(b)) > limit || Unmarshal(b, dst) != nil {
		return ErrProtocol
	}
	return nil
}

func Unmarshal(b []byte, dst any) error {
	if _, err := jsonvalue.Parse(b); err != nil || json.Unmarshal(b, dst) != nil {
		return ErrProtocol
	}
	return nil
}

// SSE calls receive for each delimited data event. EOF before a recognized
// terminal event is incomplete, even when accumulated text looks valid.
func SSE(ctx context.Context, body io.Reader, receive func([]byte) (bool, error)) error {
	limited := &io.LimitedReader{R: body, N: Limit + 1}
	sc := bufio.NewScanner(limited)
	sc.Buffer(make([]byte, 4096), 1<<20)
	var data []byte
	for sc.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if limited.N == 0 {
			return ErrProtocol
		}
		line := sc.Bytes()
		if len(line) == 0 {
			if len(data) == 0 {
				continue
			}
			done, err := receive(data[:len(data)-1])
			if done || err != nil {
				return err
			}
			data = data[:0]
			continue
		}
		if v, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			v, _ = bytes.CutPrefix(v, []byte(" "))
			data = append(data, v...)
			data = append(data, '\n')
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if sc.Err() != nil {
		return errors.New("provider stream read failed")
	}
	return reckon.ErrIncomplete
}

func Raw(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic("invalid internal wire structure")
	}
	return b
}

func NotSent(message string) error { return fmt.Errorf("%w: %s", reckon.ErrNotSent, message) }

// History checks routing and relates exactly one result to each pending call.
func History(r reckon.Request, route string) ([]json.RawMessage, error) {
	if r.Prior == nil {
		if len(r.ToolResults) > 0 {
			return nil, NotSent("tool results without continuation")
		}
		return nil, nil
	}
	var prior []json.RawMessage
	if r.Prior.Route != route || Unmarshal(r.Prior.Data, &prior) != nil || len(prior) == 0 {
		return nil, NotSent("incompatible continuation")
	}
	if len(r.ToolResults) != len(r.Prior.Pending) {
		return nil, NotSent("expected results for all pending tools")
	}
	wanted := make(map[string]bool, len(r.Prior.Pending))
	for _, id := range r.Prior.Pending {
		if id == "" || wanted[id] {
			return nil, NotSent("invalid pending tool IDs")
		}
		wanted[id] = true
	}
	for _, result := range r.ToolResults {
		if !wanted[result.ID] || !utf8.ValidString(result.Output) {
			return nil, NotSent("invalid tool result")
		}
		delete(wanted, result.ID)
		switch result.Status {
		case reckon.ToolOK, reckon.ToolInvalid, reckon.ToolDenied, reckon.ToolFailed, reckon.ToolCanceled:
		default:
			return nil, NotSent("invalid tool status")
		}
	}
	return prior, nil
}

func Continue(route string, prior, output []json.RawMessage, calls []reckon.ToolCall) *reckon.Continuation {
	history := append(prior, output...)
	c := &reckon.Continuation{Route: route, Data: Raw(history)}
	for _, call := range calls {
		c.Pending = append(c.Pending, call.ID)
	}
	return c
}

func ResultText(r reckon.ToolResult) string {
	if r.Status == reckon.ToolOK {
		return r.Output
	}
	return "Tool outcome: " + string(r.Status)
}

func CheckCalls(calls []reckon.ToolCall) bool {
	seen := map[string]bool{}
	for _, c := range calls {
		if c.ID == "" || c.Name == "" || seen[c.ID] {
			return false
		}
		seen[c.ID] = true
	}
	return true
}
