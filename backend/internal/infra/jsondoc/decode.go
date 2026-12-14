// Package jsondoc validates JSON objects before applying operator changes.
package jsondoc

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"

	json "github.com/goccy/go-json"
	"github.com/goccy/go-json/jsontext"
)

// Decode reads one complete UTF-8 object with unique keys and exact field names.
// Callers must discard dst on any error.
func Decode(data []byte, dst any) error {
	// Check the original bytes before any conversion can merge properties,
	// normalize invalid escapes, or turn a null control into its default.
	d := jsontext.NewDecoder(bytes.NewBuffer(data))
	if d.PeekKind() != '{' {
		return fmt.Errorf("expected a single JSON object")
	}
	if err := checkValue(d, reflect.TypeOf(dst)); err != nil {
		return err
	}
	if _, err := d.ReadToken(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("expected a single JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return nil
}

// JSON struct decoding may accept case-insensitive aliases. Operators
// require exact tag spelling, including flattened embedded structs.
// Opaque configuration maps still accept distinct case-sensitive keys.
func fieldType(t reflect.Type, name string) reflect.Type {
	for index := 0; index < t.NumField(); index++ {
		field := t.Field(index)
		tag, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if tag == "-" || !field.IsExported() {
			continue
		}
		if field.Anonymous && tag == "" && field.Type.Kind() == reflect.Struct {
			if child := fieldType(field.Type, name); child != nil {
				return child
			}
			continue
		}
		if tag == "" {
			tag = field.Name
		}
		if name == tag {
			return field.Type
		}
	}
	return nil
}

func checkValue(d *jsontext.Decoder, t reflect.Type) error {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	first, err := d.ReadToken()
	if err != nil {
		return fmt.Errorf("invalid JSON")
	}
	kind := first.Kind()
	if kind == jsontext.KindNumber {
		raw := first.String()
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil || !FitsNumber(raw, value) {
			return fmt.Errorf("number cannot be represented safely")
		}
		return nil
	}
	if kind == 'n' && t != nil && t.Kind() != reflect.Interface {
		return fmt.Errorf("null is not valid for a typed field")
	}
	if kind != '{' && kind != '[' {
		return nil
	}
	for d.PeekKind() != '}' && d.PeekKind() != ']' {
		var child reflect.Type
		if t != nil && (t.Kind() == reflect.Map || t.Kind() == reflect.Slice || t.Kind() == reflect.Array) {
			child = t.Elem()
		}
		if kind == '{' {
			token, err := d.ReadToken()
			if errors.Is(err, jsontext.ErrDuplicateName) {
				return fmt.Errorf("duplicate JSON property")
			}
			if err != nil {
				return fmt.Errorf("invalid JSON")
			}
			name := token.String()
			// A lost name in the JavaScript round trip can remove a scope.
			if name == "__proto__" {
				return fmt.Errorf("reserved JSON property")
			}
			if t != nil && t.Kind() == reflect.Struct {
				child = fieldType(t, name)
				if child == nil {
					return fmt.Errorf("unknown or incorrectly cased JSON property")
				}
			}
		}
		if err := checkValue(d, child); err != nil {
			return err
		}
	}
	if _, err := d.ReadToken(); err != nil {
		return fmt.Errorf("invalid JSON")
	}
	return nil
}
