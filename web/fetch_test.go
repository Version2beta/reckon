package web

import (
	"bufio"
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func TestAdmissionUsesCanonicalTargetWithoutReorderingQuery(t *testing.T) {
	u, e := parse("HTTPS://ExAmPle.COM:443/a%20b?z=2&a=%41&z=1")
	if e != nil {
		t.Fatal(e)
	}
	u, e = canonical(u)
	if e != nil || u.String() != "https://example.com/a%20b?z=2&a=%41&z=1" {
		t.Fatalf("canonical URL %v, %v", u, e)
	}
}

func TestAmbiguousDestinationsAreNotAdmitted(t *testing.T) {
	for _, raw := range []string{"https://0177.1/", "https://0x7f000001/", "https://[fe80::1%25eth0]/", "https://example.com/%252f", "https://example.com/%2e%2E"} {
		u, e := parse(raw)
		if e == nil {
			_, e = canonical(u)
		}
		if !errors.Is(e, ErrDestination) {
			t.Errorf("%s not refused: %v", raw, e)
		}
	}
	for _, s := range []string{"::ffff:127.0.0.1", "100.64.0.1", "168.63.129.16", "2001:db8::1", "64:ff9b::7f00:1", "2620:4f:8000::1"} {
		if public(netip.MustParseAddr(s)) {
			t.Errorf("admitted %s", s)
		}
	}
}

func TestHeaderBudgetDoesNotCountReadAheadBody(t *testing.T) {
	block := "HTTP/1.1 200 OK\r\nContent-Length: 4\r\n\r\n"
	reader := bufio.NewReader(strings.NewReader(block + "body"))
	got, e := readHeader(reader, int64(len(block)))
	if e != nil || string(got) != block {
		t.Fatalf("header %q %v", got, e)
	}
	body, e := readBounded(context.Background(), reader, 4)
	if e != nil || string(body) != "body" {
		t.Fatalf("body %q %v", body, e)
	}
}
