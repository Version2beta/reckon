package cleanroom_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Version2beta/reckon/cleanroom"
)

func TestTemplateDelimitersInTextContextsDoNotEscape(t *testing.T) {
	for _, pair := range []struct{ name, document string }{
		{"textarea", `<template>
  <textarea></template></textarea>
  EXCLUDED CONTENT
  <textarea><template></textarea>
</template>
<p>Visible content</p>`},
		{"title", `<template><TITLE></template></tiTLe>EXCLUDED CONTENT<title><template></title></template><p>Visible content</p>`},
	} {
		t.Run(pair.name, func(t *testing.T) {
			got, err := cleanroom.Extract(context.Background(), "source", "text/html", []byte(pair.document), cleanroom.ExtractLimits{
				InputBytes: 1024, OutputBytes: 50, Items: 64, Timeout: time.Second,
			})
			if err != nil || got.Text != "Visible content" || got.Range != (cleanroom.TextRange{Start: 0, End: 15}) {
				t.Fatalf("projection = %#v, %v", got, err)
			}
		})
	}
}

func TestUnmodeledTextContextFailsWithoutDerivative(t *testing.T) {
	got, err := cleanroom.Extract(context.Background(), "source", "text/html", []byte(`<p>Earlier text</p><plaintext>Unmodeled context</template>`), cleanroom.ExtractLimits{
		InputBytes: 1024, OutputBytes: 100, Items: 64, Timeout: time.Second,
	})
	if !errors.Is(err, cleanroom.ErrInput) || got != (cleanroom.Derivative{}) {
		t.Fatalf("projection = %#v, %v", got, err)
	}
}
