package cleanroom

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"html"
	"mime"
	"strings"
	"time"
	"unicode/utf8"
)

type ExtractLimits struct {
	InputBytes, OutputBytes, Items int
	Timeout                        time.Duration
}

type TextRange struct{ Start, End int } // Byte offsets in the derivative only.

type Derivative struct {
	Text, SourceID, SourceDigest string
	Method, Version, Coverage    string
	Range                        TextRange
}

// Extract retains the original plain text or projects text from static HTML.
// This lexical projection neither executes content nor models browser parsing,
// CSS visibility or accessibility. Malformed constructs it cannot delimit fail.
func Extract(ctx context.Context, id, format string, input []byte, limits ExtractLimits) (Derivative, error) {
	if id == "" || limits.InputBytes <= 0 || limits.OutputBytes <= 0 || limits.Items <= 0 || limits.Timeout <= 0 {
		return Derivative{}, ErrInput
	}
	ctx, cancel := context.WithTimeout(ctx, limits.Timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Derivative{}, err
	}
	if len(input) > limits.InputBytes {
		return Derivative{}, ErrLimit
	}
	if !utf8.Valid(input) {
		return Derivative{}, ErrInput
	}
	kind, params, err := mime.ParseMediaType(format)
	if err != nil || params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8") {
		return Derivative{}, ErrInput
	}
	text := string(input)
	method, version, coverage := "utf8-text", "1", "Complete UTF-8 input"
	switch kind {
	case "text/plain":
	case "text/html":
		method, version, coverage = "static-html-text", "2", "Lexical text; excludes script, style, template, title and textarea; not rendered visibility"
		text, err = staticText(ctx, text, limits)
		if err != nil {
			return Derivative{}, err
		}
	default:
		return Derivative{}, ErrInput
	}
	if err = ctx.Err(); err != nil {
		return Derivative{}, err
	}
	if len(text) > limits.OutputBytes {
		return Derivative{}, ErrLimit
	}
	sum := sha256.Sum256(input)
	return Derivative{Text: text, SourceID: id, SourceDigest: hex.EncodeToString(sum[:]), Method: method, Version: version, Coverage: coverage, Range: TextRange{0, len(text)}}, nil
}

func staticText(ctx context.Context, input string, l ExtractLimits) (string, error) {
	var out strings.Builder
	var raw string
	var templates, items int
	for input != "" {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		items++
		if items > l.Items {
			return "", ErrLimit
		}
		if raw != "" {
			// Suppressed text contexts recognize only their own closing tag.
			// In particular a template delimiter inside title or textarea is
			// text, not a change in the surrounding template state.
			i := strings.IndexByte(input, '<')
			if i < 0 {
				return "", ErrInput
			}
			input = input[i:]
			if strings.HasPrefix(input, "<!--") && raw == "script" {
				return "", ErrInput
			}
			if len(input) > 2 && input[1] == '/' && tagName(input[2:]) == raw {
				end := tagEnd(input)
				if end < 0 {
					return "", ErrInput
				}
				input = input[end:]
				raw = ""
			} else {
				input = input[1:]
			}
			continue
		}
		if input[0] != '<' {
			n := strings.IndexByte(input, '<')
			if n < 0 {
				n = len(input)
			}
			if templates == 0 {
				if err := appendText(&out, html.UnescapeString(input[:n]), l.OutputBytes); err != nil {
					return "", err
				}
			}
			input = input[n:]
			continue
		}
		if strings.HasPrefix(input, "<!--") {
			i := strings.Index(input[4:], "-->")
			if i < 0 {
				return "", ErrInput
			}
			input = input[4+i+3:]
			continue
		}
		if len(input) < 2 {
			return "", ErrInput
		}
		after := input[1:]
		closing := after[0] == '/'
		if closing {
			after = after[1:]
		}
		name := tagName(after)
		if name == "" && !strings.HasPrefix(after, "!") && !strings.HasPrefix(after, "?") {
			if templates == 0 {
				if err := appendText(&out, "<", l.OutputBytes); err != nil {
					return "", err
				}
			}
			input = input[1:]
			continue
		}
		end := tagEnd(input)
		if end < 0 {
			return "", ErrInput
		}
		input = input[end:]
		switch name {
		case "template":
			if closing {
				if templates == 0 {
					return "", ErrInput
				}
				templates--
			} else {
				templates++
			}
		case "script", "style", "title", "textarea":
			if !closing {
				raw = name
			}
		case "plaintext", "xmp", "iframe", "noembed", "noframes", "noscript":
			// Don't interpret markup inside unmodeled text contexts. Some
			// depend on browser state or do not have a normal closing tag.
			if !closing {
				return "", ErrInput
			}
		}
	}
	if raw != "" || templates != 0 {
		return "", ErrInput
	}
	return out.String(), nil
}

func appendText(out *strings.Builder, text string, cap int) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	left := cap - out.Len()
	if out.Len() != 0 {
		if left <= 0 {
			return ErrLimit
		}
		out.WriteByte(' ')
		left--
	}
	if len(text) > left {
		return ErrLimit
	}
	out.WriteString(text)
	return nil
}

func tagName(s string) string {
	n := 0
	for n < len(s) && (s[n] >= 'A' && s[n] <= 'Z' || s[n] >= 'a' && s[n] <= 'z' || n > 0 && (s[n] >= '0' && s[n] <= '9' || s[n] == '-' || s[n] == ':')) {
		n++
	}
	if n < len(s) && !strings.ContainsRune(" \t\n\r\f/>", rune(s[n])) {
		return ""
	}
	return strings.ToLower(s[:n])
}

func tagEnd(s string) int {
	var quote byte
	for i := 1; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '>':
			return i + 1
		case '<':
			return -1
		}
	}
	return -1
}
