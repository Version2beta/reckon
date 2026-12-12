// Package bedrock implements the Amazon Bedrock Converse API with explicit
// SigV4 credentials. It never resolves an ambient credential or billing route.
package bedrock

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/internal/jsonvalue"
	"github.com/Version2beta/reckon/internal/protect"
	"github.com/Version2beta/reckon/internal/wire"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	sdk "github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
)

var ErrCredentialsExpired = errors.New("Bedrock credentials expired or lack an expiry")
var ErrConfiguration = errors.New("invalid Bedrock route or capability configuration")

// Config picks one commercial AWS region, model or explicit inference profile,
// and credential snapshot. Account is a non-secret billing account label, not
// an STS assertion. Obtain and refresh credentials outside this adapter.
type Config struct {
	Region, Model, Account      string
	Credentials                 aws.Credentials
	ServiceTier, Project        string // Empty tier requests default; Project is the optional Bedrock project identifier.
	StructuredOutput            bool   // Require Bedrock native JSON schema when a request has a schema.
	ReasoningEffort             string // Bedrock outputConfig.effort, only for models known to support it.
	ClaudeAdaptiveThinking      bool   // Adds the Claude-specific additional request field.
	Timeout                     time.Duration
	RequestBytes, ResponseBytes int64             // Defaults: 1 MiB and 8 MiB, respectively.
	Transport                   http.RoundTripper // Trusted custom transport for ordinary calls only.
}

type Client struct {
	cfg      Config
	route    reckon.ProviderRoute
	instance string
	sdk      *sdk.Client
}

var regionPattern = regexp.MustCompile(`^[a-z]{2}(?:-[a-z]+)+-[0-9]+$`)
var labelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_:.\-/]*$`)

func label(s string) bool { return len(s) <= 2048 && labelPattern.MatchString(s) }

func New(c Config) (*Client, error) { return newClient(c, nil, false) }

// NewProtected qualifies only a regional foundation-model ARN. An inference
// profile may route outside the named region; prompt ARNs may add context.
// Neither is admitted by this fresh, tool-free protected constructor.
func NewProtected(c Config, o reckon.ProtectedOptions, fixture *reckon.ProviderFixture) (*reckon.ProtectedModel, error) {
	if c.Transport != nil || o.Account != c.Account || !regionalFoundation(c.Region, c.Model) {
		return nil, reckon.ErrProtection
	}
	m, err := newClient(c, fixture, true)
	if err != nil {
		return nil, err
	}
	return reckon.BindProtected(protect.AdapterKey(), m, m.route, o)
}

func explicitModel(region, model string) bool {
	if !label(model) {
		return false
	}
	if !strings.HasPrefix(model, "arn:") {
		return !strings.Contains(model, "/")
	}
	a, err := arn.Parse(model)
	if err != nil || a.Partition != "aws" || a.Service != "bedrock" || a.Region != region {
		return false
	}
	kind, id, ok := strings.Cut(a.Resource, "/")
	if !ok || id == "" || strings.Contains(id, "/") {
		return false
	}
	// No stored prompt, prompt router, or other route that can install
	// additional context or silently choose an unapproved model.
	switch kind {
	case "foundation-model", "inference-profile", "application-inference-profile", "provisioned-model", "custom-model-deployment":
		return true
	}
	return false
}

func regionalFoundation(region, model string) bool {
	tail, ok := strings.CutPrefix(model, "arn:aws:bedrock:"+region+"::foundation-model/")
	return ok && strings.Contains(tail, ".") && !strings.Contains(tail, "/") && label(tail)
}

// Only the exact directly selected resource has the documented model limits.
func directGPTOSS20B(region, model string) bool {
	const id = "openai.gpt-oss-20b-1:0"
	return model == id || model == "arn:aws:bedrock:"+region+"::foundation-model/"+id
}

func knownTier(tier string) bool {
	switch tier {
	case "default", "priority", "flex", "reserved":
		return true
	default:
		return false
	}
}

func newClient(c Config, fixture *reckon.ProviderFixture, protected bool) (*Client, error) {
	if !regionPattern.MatchString(c.Region) || strings.HasPrefix(c.Region, "cn-") || strings.HasPrefix(c.Region, "us-gov-") || strings.HasPrefix(c.Region, "us-iso") ||
		!explicitModel(c.Region, c.Model) || !label(c.Account) || c.Project != "" && !label(c.Project) ||
		c.Timeout <= 0 || !safeCredential(c.Credentials.AccessKeyID) || !safeCredential(c.Credentials.SecretAccessKey) ||
		c.Credentials.SessionToken != "" && !safeCredential(c.Credentials.SessionToken) {
		return nil, ErrConfiguration
	}
	if c.Credentials.SessionToken != "" && !c.Credentials.CanExpire {
		return nil, ErrCredentialsExpired
	}
	if c.RequestBytes == 0 {
		c.RequestBytes = 1 << 20
	}
	if c.ResponseBytes == 0 {
		c.ResponseBytes = wire.Limit
	}
	if c.RequestBytes < 1 || c.RequestBytes == 1<<63-1 || c.ResponseBytes < 1 || c.ResponseBytes == 1<<63-1 {
		return nil, ErrConfiguration
	}
	if c.ServiceTier == "" {
		c.ServiceTier = "default"
	}
	if !knownTier(c.ServiceTier) {
		return nil, diagnostic(UnsupportedParameter, "", ErrConfiguration)
	}
	switch c.ReasoningEffort {
	case "", "low", "medium", "high":
	case "xhigh", "max":
		if directGPTOSS20B(c.Region, c.Model) {
			return nil, diagnostic(IncompatibleModel, "", ErrConfiguration)
		}
	default:
		return nil, diagnostic(UnsupportedParameter, "", ErrConfiguration)
	}
	if c.ClaudeAdaptiveThinking && !strings.Contains(c.Model, "anthropic.claude-") {
		return nil, diagnostic(IncompatibleModel, "", ErrConfiguration)
	}
	origin := "https://bedrock-runtime." + c.Region + ".amazonaws.com"
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if fixture != nil {
		u, e := url.Parse(fixture.Endpoint)
		if e != nil || u.Scheme != "https" || !strings.HasSuffix(u.Hostname(), ".test") || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(fixture.Endpoint, "#") {
			return nil, ErrConfiguration
		}
		tlsConfig.RootCAs = x509.NewCertPool()
		if !tlsConfig.RootCAs.AppendCertsFromPEM(fixture.TrustPEM) {
			return nil, ErrConfiguration
		}
		origin = u.String()
	}
	tr := c.Transport
	if tr == nil {
		// Disable implicit proxies, compression, and connection reuse. The SDK is
		// also configured for one attempt; the HTTP boundary refuses a second send.
		proto := new(http.Protocols)
		proto.SetHTTP1(true)
		tr = &http.Transport{TLSClientConfig: tlsConfig, Protocols: proto, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 1 << 20}
	}
	next := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	boundary := &transport{next: next, origin: origin, model: c.Model, reqLimit: c.RequestBytes, respLimit: c.ResponseBytes, credentials: c.Credentials, protected: protected}
	// No LoadDefaultConfig, profile discovery, STS, metadata, or signer fallback.
	client := sdk.New(sdk.Options{Region: c.Region, BaseEndpoint: aws.String(origin), HTTPClient: boundary, Retryer: aws.NopRetryer{},
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) { return c.Credentials, nil })})
	target := reckon.ProviderRoute{Provider: "bedrock", Endpoint: origin, Model: c.Model, Account: c.Account, Region: c.Region,
		Authentication: "sigv4", Reasoning: c.ReasoningEffort, ServiceTier: c.ServiceTier, Project: c.Project, Fixture: fixture != nil}
	if c.ClaudeAdaptiveThinking {
		target.Thinking = "adaptive"
	}
	return &Client{cfg: c, route: target, instance: "bedrock:" + rand.Text(), sdk: client}, nil
}

func safeCredential(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool { return r <= 32 || r >= 127 }) < 0
}
func expired(c aws.Credentials) bool {
	return c.CanExpire && (c.Expires.IsZero() || !time.Now().Before(c.Expires))
}
func (c *Client) ProviderRoute() reckon.ProviderRoute {
	if c == nil {
		return reckon.ProviderRoute{}
	}
	return c.route
}

type invocationKey struct{}
type invocation struct {
	delivery  reckon.Delivery
	written   atomic.Bool
	sent      bool
	stream    bool
	requestID string
	body      *streamBody
}

type transport struct {
	next                *http.Client
	origin, model       string
	reqLimit, respLimit int64
	credentials         aws.Credentials
	protected           bool
}

// Preserve context cancellation but never forward caller-provided trace hooks
// that could observe signed Authorization or temporary-session headers.
type transportContext struct{ context.Context }

func (transportContext) Value(any) any { return nil }

func (t *transport) Do(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	trace, _ := ctx.Value(invocationKey{}).(*invocation)
	op := protect.From(ctx)
	if trace == nil || trace.sent || t.protected != (op != nil) {
		return nil, reckon.ErrProtection
	}
	path := "/model/" + t.model + "/converse"
	if trace.stream {
		path += "-stream"
	}
	if req.Method != http.MethodPost || req.URL.Scheme+"://"+req.URL.Host != t.origin || req.URL.Path != path || req.URL.User != nil || req.URL.RawQuery != "" || req.URL.ForceQuery || req.URL.Fragment != "" || req.Body == nil {
		return nil, reckon.ErrProtection
	}
	if req.Host != "" && req.Host != req.URL.Host {
		return nil, reckon.ErrProtection
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if expired(t.credentials) {
		return nil, ErrCredentialsExpired
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, t.reqLimit+1))
	req.Body.Close()
	if err != nil {
		return nil, wire.ErrProtocol
	}
	if int64(len(body)) > t.reqLimit {
		return nil, reckon.ErrWireLimit
	}
	// Marshal and sign once, admit the resulting body, then transmit those bytes.
	if op != nil {
		if err := op.Admit(ctx, body); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if expired(t.credentials) {
		return nil, ErrCredentialsExpired
	}
	req = req.WithContext(httptrace.WithClientTrace(transportContext{ctx}, &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			trace.written.Store(info.Err == nil)
			if op != nil {
				op.Written.Store(info.Err == nil)
			}
		},
	}))
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.GetBody = nil
	if enc := req.Header.Get("Accept-Encoding"); enc != "" && enc != "identity" {
		return nil, reckon.ErrProtection
	}
	req.Header.Set("Accept-Encoding", "identity")
	trace.sent = true
	trace.delivery.Started = true
	if op != nil {
		op.Started = true
	}
	resp, err := t.next.Do(req)
	if err != nil {
		return nil, err
	}
	trace.delivery.Acknowledged, trace.delivery.HTTPStatus = true, resp.StatusCode
	trace.requestID = requestID(resp.Header, body)
	if op != nil {
		op.Acknowledged = true
	}
	enc := resp.Header.Values("Content-Encoding")
	limit := t.respLimit
	if op != nil {
		limit = min(limit, op.ResponseBytes)
	}
	switch {
	case len(enc) > 1 || len(enc) == 1 && !strings.EqualFold(strings.TrimSpace(enc[0]), "identity"):
		resp.Body.Close()
		return nil, wire.ErrProtocol
	case resp.ContentLength > limit:
		resp.Body.Close()
		return nil, reckon.ErrWireLimit
	}
	if trace.stream && resp.StatusCode == http.StatusOK {
		trace.body = &streamBody{ReadCloser: &limitedBody{ReadCloser: resp.Body, left: limit}}
		resp.Body = trace.body
		return resp, nil
	}

	// The SDK can decode a valid JSON prefix of a malformed success or
	// error body. Establish framing and validate the entire document first.
	payload, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	resp.Body.Close()
	if int64(len(payload)) > limit {
		return nil, reckon.ErrWireLimit
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || err == nil && resp.ContentLength >= 0 && int64(len(payload)) < resp.ContentLength {
		return nil, diagnostic(Truncated, "", wire.ErrProtocol)
	}
	if err != nil || resp.ContentLength >= 0 && int64(len(payload)) != resp.ContentLength {
		return nil, wire.ErrProtocol
	}
	if resp.StatusCode == http.StatusOK {
		if _, err := jsonvalue.Parse(payload); err != nil {
			return nil, wire.ErrProtocol
		}
	} else if len(payload) != 0 {
		value, err := jsonvalue.Parse(payload)
		if _, object := value.(map[string]any); err != nil || !object {
			// A malformed envelope supplies no body-derived code. Preserve
			// HTTP status and let the SDK consider the independent header.
			payload = nil
			resp.ContentLength = 0
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(payload))
	return resp, nil
}

type limitedBody struct {
	io.ReadCloser
	left int64
}

func (r *limitedBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	p = p[:min(int64(len(p)), r.left+1)]
	n, err := r.ReadCloser.Read(p)
	if int64(n) > r.left {
		r.left = 0
		return n - 1, reckon.ErrWireLimit
	}
	r.left -= int64(n)
	return n, err
}
