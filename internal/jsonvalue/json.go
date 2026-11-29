// Package jsonvalue validates JSON without losing ambiguous values during decode.
package jsonvalue

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

// Parse rejects duplicate properties before they can be lost by decoding.
func Parse(raw []byte) (any, error) {
	if !utf8.Valid(raw) || !validEscapes(raw) {
		return nil, errors.New("invalid JSON encoding")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	v, err := readValue(d, 0)
	if err != nil {
		return nil, err
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, errors.New("trailing JSON content")
	}
	return v, nil
}

// encoding/json replaces unpaired escaped surrogates with U+FFFD. Reject them
// rather than quietly changing model text or validated tool arguments.
func validEscapes(raw []byte) bool {
	for i := 0; i+1 < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' || i+4 >= len(raw) {
			continue
		}
		nibble := raw[i+2] | 0x20
		if (raw[i+1] | 0x20) != 'd' {
			continue
		}
		if nibble >= 'c' && nibble <= 'f' {
			return false
		}
		if nibble != '8' && nibble != '9' && nibble != 'a' && nibble != 'b' {
			continue
		}
		if i+10 >= len(raw) || raw[i+5] != '\\' || raw[i+6] != 'u' || (raw[i+7]|0x20) != 'd' {
			return false
		}
		low := raw[i+8] | 0x20
		if low < 'c' || low > 'f' {
			return false
		}
		i += 10
	}
	return true
}

func readValue(d *json.Decoder, depth int) (any, error) {
	if depth > 64 {
		return nil, errors.New("JSON nesting exceeds limit")
	}
	tok, err := d.Token()
	if err != nil {
		return nil, errors.New("invalid JSON")
	}
	switch tok {
	case json.Delim('{'):
		m := map[string]any{}
		for d.More() {
			k, e := d.Token()
			if e != nil {
				return nil, errors.New("invalid JSON object")
			}
			key, ok := k.(string)
			if !ok {
				return nil, errors.New("invalid JSON key")
			}
			if _, ok = m[key]; ok {
				return nil, errors.New("duplicate JSON property")
			}
			v, e := readValue(d, depth+1)
			if e != nil {
				return nil, e
			}
			m[key] = v
		}
		if _, err = d.Token(); err != nil {
			return nil, errors.New("unterminated JSON object")
		}
		return m, nil
	case json.Delim('['):
		list := []any{}
		for d.More() {
			v, e := readValue(d, depth+1)
			if e != nil {
				return nil, e
			}
			list = append(list, v)
		}
		if _, err = d.Token(); err != nil {
			return nil, errors.New("unterminated JSON array")
		}
		return list, nil
	default:
		if _, ok := tok.(json.Delim); ok {
			return nil, errors.New("invalid JSON delimiter")
		}
		return tok, nil
	}
}
