package reckon

import (
	"encoding/json"
	"errors"
	"strings"
	"text/template"

	"github.com/Version2beta/reckon/internal/jsonvalue"
)

// JSONContext encodes selected context using encoding/json.
func JSONContext[T any](value T) (string, error) {
	b, e := json.Marshal(value)
	return string(b), e
}

// TemplateContext executes an application-owned Go text template.
func TemplateContext[T any](tmpl *template.Template, value T) (string, error) {
	var b strings.Builder
	if tmpl == nil {
		return "", errors.New("missing context template")
	}
	if err := tmpl.Execute(&b, value); err != nil {
		return "", err
	}
	return b.String(), nil
}

type schema struct {
	kind  string
	props map[string]*schema
	items *schema
	enum  []string
}

func compile(raw json.RawMessage) (*schema, error) {
	v, err := jsonvalue.Parse(raw)
	if err != nil {
		return nil, err
	}
	s, err := compileNode(v)
	if err != nil {
		return nil, err
	}
	if s.kind != "object" {
		return nil, errors.New("schema root must be an object")
	}
	return s, nil
}

func compileNode(raw any) (*schema, error) {
	bad := errors.New("unsupported or malformed schema")
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, bad
	}
	kind, _ := m["type"].(string)
	s := &schema{kind: kind}
	for k, v := range m {
		switch k {
		case "type":
		case "description":
			if _, ok := v.(string); !ok {
				return nil, bad
			}
		case "properties", "required", "additionalProperties":
			if kind != "object" {
				return nil, bad
			}
		case "items":
			if kind != "array" {
				return nil, bad
			}
		case "enum":
			if kind != "string" {
				return nil, bad
			}
		default:
			return nil, bad
		}
	}
	switch kind {
	case "object":
		props, ok := m["properties"].(map[string]any)
		required, ok2 := m["required"].([]any)
		closed, ok3 := m["additionalProperties"].(bool)
		if !ok || !ok2 || !ok3 || closed || len(props) != len(required) {
			return nil, bad
		}
		s.props = make(map[string]*schema, len(props))
		for _, x := range required {
			key, ok := x.(string)
			if !ok || s.props[key] != nil {
				return nil, bad
			}
			child, err := compileNode(props[key])
			if err != nil {
				return nil, err
			}
			s.props[key] = child
		}
	case "array":
		child, err := compileNode(m["items"])
		if err != nil {
			return nil, err
		}
		s.items = child
	case "string":
		if e, exists := m["enum"]; exists {
			list, ok := e.([]any)
			if !ok || len(list) == 0 {
				return nil, bad
			}
			for _, x := range list {
				str, ok := x.(string)
				if !ok {
					return nil, bad
				}
				s.enum = append(s.enum, str)
			}
		}
	case "integer", "number", "boolean":
	default:
		return nil, bad
	}
	return s, nil
}

func (s *schema) matches(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		if s.kind != "object" || len(x) != len(s.props) {
			return false
		}
		for k, v := range x {
			if s.props[k] == nil || !s.props[k].matches(v) {
				return false
			}
		}
		return true
	case []any:
		if s.kind != "array" {
			return false
		}
		for _, v := range x {
			if !s.items.matches(v) {
				return false
			}
		}
		return true
	case string:
		if s.kind != "string" {
			return false
		}
		if len(s.enum) == 0 {
			return true
		}
		for _, value := range s.enum {
			if x == value {
				return true
			}
		}
	case bool:
		return s.kind == "boolean"
	case json.Number:
		return s.kind == "number" || s.kind == "integer" && !strings.ContainsAny(string(x), ".eE")
	}
	return false
}

func (s *schema) check(raw []byte) error {
	v, err := jsonvalue.Parse(raw)
	if err != nil {
		return err
	}
	if !s.matches(v) {
		return errors.New("JSON does not match schema")
	}
	return nil
}

func decode[T any](s *schema, text string) (T, error) {
	var value, zero T
	if err := s.check([]byte(text)); err != nil {
		return zero, err
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.DisallowUnknownFields()
	d.UseNumber()
	if err := d.Decode(&value); err != nil {
		return zero, errors.New("JSON does not match Go output type")
	}
	return value, nil
}
