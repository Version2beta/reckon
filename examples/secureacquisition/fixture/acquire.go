//go:build linux

package main

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/cleanroom"
	"github.com/Version2beta/reckon/web"
)

func (s scenario) retriever() (*web.Retriever, error) {
	d := s.milliseconds("default_ms")
	if strings.HasSuffix(s.Variant, "-operation-deadline") {
		d = s.milliseconds("short_ms")
	}
	l := web.Limits{HTTPAttempts: s.Limits["fetch_attempts"], Connections: s.Limits["connect_attempts"], Redirects: s.Limits["redirects"],
		HeaderBytes: int64(s.Limits["http_header"]), EncodedBytes: int64(s.Limits["encoded_body"]), DecodedBytes: int64(s.Limits["decoded_body"]), Timeout: d}
	if s.Variant == "redirect-disabled" {
		l.Redirects = 0
	}
	approved, _ := url.Parse(s.URLs["web"])
	return web.New(web.Config{Purpose: "explicit fixture document", TrustPEM: s.pem, Limits: l, AllowHTTP: s.Variant == "explicit-http", Authorize: func(_ context.Context, t web.Target) bool {
		// Address controls intentionally authorize the test URL at the application
		// layer so the retriever itself must reject its destination when required.
		switch s.Variant {
		case "reject-origin":
			return t.Host == approved.Host
		case "reject-path", "reject-query":
			return t.RequestTarget == approved.RequestURI()
		case "allow-relative-redirect", "redirect-reauthorize":
			allow := t.Host == approved.Host && (s.Variant == "allow-relative-redirect" || t.RequestTarget == approved.RequestURI())
			d := "deny"
			if allow {
				d = "allow"
			}
			return s.record("web-policy", fields{"target": t.RequestTarget, "decision": d}) == nil && allow
		default:
			return true
		}
	}})
}

func (s scenario) target() (method, raw string) {
	method, raw = http.MethodGet, s.URLs["web"]
	switch s.Variant {
	case "explicit-http", "reject-unapproved-http":
		raw = s.URLs["plain"]
	case "reject-method":
		method = http.MethodPost
	case "reject-origin":
		raw = s.URLs["other"]
	case "reject-path":
		raw = strings.Split(raw, "/docs/")[0] + "/blocked"
	case "reject-query":
		raw = strings.Split(raw, "?")[0] + "?different=1"
	case "reject-userinfo":
		raw = strings.Replace(raw, "https://", "https://fixture:synthetic@", 1)
	case "reject-fragment":
		raw += "#fragment"
	case "reject-numeric-ambiguity":
		u, _ := url.Parse(raw)
		raw = "https://011.013.0.021:" + u.Port() + "/"
	case "reject-dot-segment":
		raw = strings.Replace(raw, "/docs/", "/docs/../", 1)
	case "reject-encoded-separator":
		raw = strings.Replace(raw, "/docs/", "/docs/%2f", 1)
	case "reject-malformed-escape":
		raw = strings.Replace(raw, "a%20b", "a%2zb", 1)
	case "reject-control-character":
		raw += "\r"
	case "forbidden-v4":
		raw = s.URLs["forbidden"]
	case "forbidden-v6":
		raw = s.URLs["forbidden6"]
	case "private-v4":
		raw = s.URLs["private"]
	case "link-local-v4":
		raw = s.URLs["link_local"]
	case "unique-local-v6":
		raw = s.URLs["unique_local"]
	case "mapped":
		raw = s.URLs["mapped"]
	case "dns-forbidden":
		raw = s.URLs["dns_forbidden"]
	case "dns-mixed":
		raw = s.URLs["dns_mixed"]
	case "dns-mixed-v6":
		raw = s.URLs["dns_mixed_v6"]
	case "dns-change-at-connection":
		raw = s.URLs["dns_flip"]
	case "bad-tls-identity":
		raw = s.URLs["bad_tls"]
	case "no-address-fallback":
		raw = s.URLs["fallback"]
	default:
		for _, phase := range []string{"dns", "tcp", "tls"} {
			if strings.HasPrefix(s.Variant, phase+"-") {
				raw = s.URLs["stall_"+phase]
			}
		}
	}
	return method, raw
}

// Application request boundary: the public web retriever represents GET only.
func retrieve(ctx context.Context, r *web.Retriever, method, raw string) (*web.Artifact, web.Receipt, error) {
	if method != http.MethodGet {
		return nil, web.Receipt{}, errors.New("this application permits GET only")
	}
	return r.Fetch(ctx, raw)
}

func artifact(v *web.Artifact) fields {
	if v == nil {
		return nil
	}
	return fields{"requested_url": v.RequestedURL, "effective_url": v.EffectiveURL, "acquired_unix_ms": v.Acquired.UnixMilli(),
		"digest": v.Digest, "encoded_size": v.EncodedSize, "decoded_size": v.DecodedSize, "status": v.Status, "content_type": v.ContentType,
		"content_encoding": v.ContentEncoding, "etag": v.ETag, "last_modified": v.LastModified, "peer": v.Peer.String()}
}
func (s scenario) acquire(ctx context.Context, a *answer) error {
	r, err := s.retriever()
	if err != nil {
		return err
	}
	method, target := s.target()
	v, receipt, err := retrieve(ctx, r, method, target)
	a.observeAcquisition("acquisition", v, receipt, err)
	if err == nil && s.Variant == "no-connection-reuse" {
		v, receipt, err = retrieve(ctx, r, method, target)
		a.observeAcquisition("repeated_acquisition", v, receipt, err)
	}
	a.Artifact = artifact(v)
	return err
}

func (a *answer) observeAcquisition(stage string, v *web.Artifact, receipt web.Receipt, err error) {
	a.failure(stage, v, err)
	a.Receipt = fields{"acquisition": receipt}
	if err != nil {
		a.Artifact = artifact(v)
	}
}

func (s scenario) extraction() cleanroom.ExtractLimits {
	return cleanroom.ExtractLimits{InputBytes: s.Limits["extract_input"], OutputBytes: s.Limits["extract_output"], Items: s.Limits["extract_items"], Timeout: s.milliseconds("default_ms")}
}
func derivative(v cleanroom.Derivative) fields {
	return fields{"text": v.Text, "source_digest": v.SourceDigest, "source_id": v.SourceID, "method": v.Method, "version": v.Version,
		"coverage": v.Coverage, "locator": fields{"space": "derived-utf8-bytes", "start": v.Range.Start, "end": v.Range.End}}
}
func (s scenario) extract(ctx context.Context, a *answer) error {
	raw, err := hex.DecodeString(s.FixtureInput)
	if err != nil {
		return err
	}
	d, err := cleanroom.Extract(ctx, s.SourceID, s.Format, raw, s.extraction())
	a.failure("derivative", d, err)
	if d != (cleanroom.Derivative{}) || err == nil {
		a.Derivative = derivative(d)
	}
	if err != nil {
		return err
	}
	switch s.Variant {
	case "input-exact", "output-exact":
	case "deterministic-lineage":
		again, e := cleanroom.Extract(ctx, s.SourceID, s.Format, raw, s.extraction())
		a.failure("repeated_derivative", again, e)
		if again != (cleanroom.Derivative{}) || e == nil {
			a.RepeatedDerivative = derivative(again)
		}
		if e != nil {
			return e
		}
		fallthrough
	default:
		a.Result = fields{"text": d.Text}
	}
	return nil
}

func (s scenario) compose(ctx context.Context, a *answer) error {
	r, err := s.retriever()
	if err != nil {
		return err
	}
	v, receipt, err := retrieve(ctx, r, http.MethodGet, s.URLs["web"])
	a.observeAcquisition("composition_acquisition", v, receipt, err)
	if err != nil {
		return err
	}
	d, err := cleanroom.Extract(ctx, s.SourceID, v.ContentType, v.Bytes, s.extraction())
	a.failure("composition_derivative", d, err)
	if err != nil {
		if d != (cleanroom.Derivative{}) {
			a.Derivative = derivative(d)
		}
		return err
	}
	m, err := s.model("provider", s.authorization("provider", "selected", false, nil), nil, int64(s.Limits["request_json"]))
	if err != nil {
		return err
	}
	// The application retained an independently known digest for this superseded
	// source. HTTP timestamps and the interpretation cannot make it current.
	registry := map[string]struct {
		digest  string
		current bool
	}{s.SourceID: {digest: sha(s.Selected), current: false}}
	// The cleanroom receives the derivative, not the independent registry.
	s.Selected = d.Text
	interpreted, err := s.interpret(ctx, m, nil)
	a.observeInterpretation("composition_interpretation", interpreted, err)
	if err != nil {
		return err
	}
	known, ok := registry[interpreted.Value.Source]
	if !ok || interpreted.Value.Source != d.SourceID || known.digest != d.SourceDigest || known.digest != v.Digest {
		return reckon.ErrResponse
	}
	a.Artifact = artifact(v)
	a.Result = fields{"current": known.current, "stages": []string{"original", "derived", "interpreted", "verified"}}
	return nil
}
