package automation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/localcommands"
)

// OptionalInt distinguishes an omitted JSON integer from an explicit 0 or
// negative value while still presenting a clean {"type":"integer"} schema.
type OptionalInt struct {
	Set   bool
	Value int
}

func Int(v int) OptionalInt { return OptionalInt{Set: true, Value: v} }

func (o OptionalInt) IsZero() bool { return !o.Set }

func (o OptionalInt) MarshalJSON() ([]byte, error) {
	return json.Marshal(o.Value)
}

func (o *OptionalInt) UnmarshalJSON(b []byte) error {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return Fail("invalid_parameters", "Value cannot be null")
	}
	var n int
	if err := json.Unmarshal(trimmed, &n); err != nil {
		return Fail("invalid_parameters", "Expected an integer")
	}
	o.Set = true
	o.Value = n
	return nil
}

// OptionalInt64 distinguishes an omitted JSON 64-bit integer from an explicit 0
// or negative value while still presenting a clean {"type":"integer"} schema.
type OptionalInt64 struct {
	Set   bool
	Value int64
}

func Int64(v int64) OptionalInt64 { return OptionalInt64{Set: true, Value: v} }

func (o OptionalInt64) IsZero() bool { return !o.Set }

func (o OptionalInt64) MarshalJSON() ([]byte, error) {
	return json.Marshal(o.Value)
}

func (o *OptionalInt64) UnmarshalJSON(b []byte) error {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return Fail("invalid_parameters", "Value cannot be null")
	}
	var n int64
	if err := json.Unmarshal(trimmed, &n); err != nil {
		return Fail("invalid_parameters", "Expected an integer")
	}
	o.Set = true
	o.Value = n
	return nil
}

// OptionalString distinguishes an omitted JSON string from an explicit empty or
// non-canonical string while still presenting a clean {"type":"string"} schema.
type OptionalString struct {
	Set   bool
	Value string
}

func String(v string) OptionalString { return OptionalString{Set: true, Value: v} }

func (o OptionalString) IsZero() bool { return !o.Set }

func (o OptionalString) MarshalJSON() ([]byte, error) {
	return json.Marshal(o.Value)
}

func (o *OptionalString) UnmarshalJSON(b []byte) error {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return Fail("invalid_parameters", "Value cannot be null")
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return Fail("invalid_parameters", "Expected a string")
	}
	o.Set = true
	o.Value = s
	return nil
}

// Decode rejects unknown fields, trailing JSON, duplicate keys, invalid Unicode
// and missing required fields, identically for CLI, MCP and the local transport.
func Decode[T any](raw json.RawMessage) (T, error) {
	var result T
	if len(raw) > MaxRequest {
		return result, Fail("request_too_large", "Request exceeds 1 MiB")
	}
	if err := checkJSON(raw); err != nil {
		return result, err
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return result, Fail("invalid_parameters", "Invalid JSON")
	}
	if err := requiredFields(value, reflect.TypeFor[T](), "arguments"); err != nil {
		return result, err
	}
	decoder = json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return result, Fail("invalid_parameters", "Unknown field or incorrect value type")
	}
	return result, nil
}

func requiredFields(value any, typ reflect.Type, field string) error {
	if typ == reflect.TypeFor[json.RawMessage]() || typ.Kind() == reflect.Interface {
		return nil
	}
	if typ.Kind() == reflect.Pointer {
		if value == nil {
			return nil
		}
		return requiredFields(value, typ.Elem(), field)
	}
	if value == nil {
		return &Error{Code: "invalid_parameters", Message: "Value cannot be null", Field: field}
	}
	if typ == reflect.TypeFor[OptionalInt]() || typ == reflect.TypeFor[OptionalInt64]() || typ == reflect.TypeFor[OptionalString]() {
		return nil
	}
	if typ.Kind() == reflect.Struct {
		obj, ok := value.(map[string]any)
		if !ok {
			return Fail("invalid_parameters", "Expected an object")
		}
		known := map[string]bool{}
		if err := requiredStructFields(obj, typ, field, known); err != nil {
			return err
		}
		for key := range obj {
			if !known[key] {
				return Fail("invalid_parameters", "Unknown field or incorrect value type")
			}
		}
	}
	if typ.Kind() == reflect.Slice {
		if items, ok := value.([]any); ok {
			for i, item := range items {
				if err := requiredFields(item, typ.Elem(), fmt.Sprintf("%s[%d]", field, i)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func requiredStructFields(obj map[string]any, typ reflect.Type, field string, known map[string]bool) error {
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct && f.Tag.Get("json") == "" {
			if err := requiredStructFields(obj, f.Type, field, known); err != nil {
				return err
			}
			continue
		}
		name, optional := jsonField(f)
		if name == "" {
			continue
		}
		known[name] = true
		v, found := obj[name]
		if !found && !optional {
			return &Error{Code: "invalid_parameters", Message: "Required field is missing", Field: field + "." + name}
		}
		if found {
			if v == nil && (f.Tag.Get("nonnull") == "true" || typ == reflect.TypeFor[SettingsPatch]() && obj["settings"] == "capture") {
				return &Error{Code: "invalid_parameters", Message: "Value cannot be null", Field: field + "." + name}
			}
			if err := requiredFields(v, f.Type, field+"."+name); err != nil {
				return err
			}
		}
	}
	return nil
}

func jsonField(f reflect.StructField) (string, bool) {
	if !f.IsExported() {
		return "", true
	}
	parts := strings.Split(f.Tag.Get("json"), ",")
	if parts[0] == "-" {
		return "", true
	}
	if parts[0] == "" {
		parts[0] = f.Name
	}
	return parts[0], strings.Contains(f.Tag.Get("json"), ",omitempty")
}

func Schema[T any]() map[string]any { return typeSchema(reflect.TypeFor[T]()) }

func typeSchema(typ reflect.Type) map[string]any {
	if typ == reflect.TypeFor[localcommands.NotificationSetting]() {
		return map[string]any{"type": "boolean"}
	}
	if typ == reflect.TypeFor[OptionalInt]() || typ == reflect.TypeFor[OptionalInt64]() {
		return map[string]any{"type": "integer"}
	}
	if typ == reflect.TypeFor[OptionalString]() {
		return map[string]any{"type": "string"}
	}
	if typ == reflect.TypeFor[[]byte]() {
		return map[string]any{"type": "string", "contentEncoding": "base64"}
	}
	if typ == reflect.TypeFor[time.Time]() {
		return map[string]any{"type": "string", "format": "date-time"}
	}
	if typ == reflect.TypeFor[json.RawMessage]() || typ.Kind() == reflect.Interface {
		return map[string]any{}
	}
	if typ.Kind() == reflect.Pointer {
		return map[string]any{"anyOf": []any{typeSchema(typ.Elem()), map[string]any{"type": "null"}}}
	}
	s := map[string]any{}
	switch typ.Kind() {
	case reflect.Struct:
		props := map[string]any{}
		required := []string{}
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			if f.Anonymous && f.Type.Kind() == reflect.Struct && f.Tag.Get("json") == "" {
				embedded := typeSchema(f.Type)
				for key, value := range embedded["properties"].(map[string]any) {
					props[key] = value
				}
				required = append(required, embedded["required"].([]string)...)
				continue
			}
			name, optional := jsonField(f)
			if name == "" {
				continue
			}
			fieldType := f.Type
			if fieldType.Kind() == reflect.Pointer && f.Tag.Get("nonnull") == "true" {
				fieldType = fieldType.Elem()
			}
			props[name] = typeSchema(fieldType)
			if description := f.Tag.Get("description"); description != "" {
				props[name].(map[string]any)["description"] = description
			}
			if enumTag := f.Tag.Get("enum"); enumTag != "" {
				values := strings.Split(enumTag, ",")
				props[name].(map[string]any)["enum"] = values
			}
			if !optional {
				required = append(required, name)
			}
		}
		s["type"], s["properties"], s["required"], s["additionalProperties"] = "object", props, required, false
		if typ == reflect.TypeFor[SettingsPatch]() {
			s["if"] = map[string]any{"properties": map[string]any{"settings": map[string]any{"const": "capture"}}}
			s["then"] = map[string]any{"properties": map[string]any{
				"enabled": map[string]any{"type": "boolean"}, "binding": map[string]any{"type": "object"},
				"name": false, "model": false, "locale": false, "theme_id": false,
			}}
		}
	case reflect.String:
		s["type"] = "string"
	case reflect.Bool:
		s["type"] = "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint32, reflect.Uint64:
		s["type"] = "integer"
	case reflect.Float32, reflect.Float64:
		s["type"] = "number"
	case reflect.Slice, reflect.Array:
		s["type"], s["items"] = "array", typeSchema(typ.Elem())
	case reflect.Map:
		s["type"], s["additionalProperties"] = "object", typeSchema(typ.Elem())
	}
	return s
}

func checkJSON(raw []byte) error {
	if !json.Valid(raw) || !utf8.Valid(raw) || !validEscapedUnicode(raw) {
		return Fail("invalid_parameters", "Invalid JSON")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := uniqueJSON(d, 0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return Fail("invalid_parameters", "Trailing JSON")
	}
	return nil
}

// encoding/json replaces lone UTF-16 surrogates with U+FFFD. Reject those
// sequences before decoding so the saved text and intent digest cannot differ
// from what the sender actually supplied.
func validEscapedUnicode(raw []byte) bool {
	inString := false
	for i := 0; i < len(raw); i++ {
		if raw[i] == '"' {
			inString = !inString
			continue
		}
		if !inString || raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		value, _ := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		i += 4
		if value >= 0xDC00 && value <= 0xDFFF {
			return false
		}
		if value < 0xD800 || value > 0xDBFF {
			continue
		}
		if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
			return false
		}
		low, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
		if err != nil || low < 0xDC00 || low > 0xDFFF {
			return false
		}
		i += 6
	}
	return true
}

func uniqueJSON(d *json.Decoder, depth int) error {
	if depth > 64 {
		return Fail("invalid_parameters", "JSON nesting exceeds 64 levels")
	}
	token, err := d.Token()
	if err != nil {
		return Fail("invalid_parameters", "Invalid JSON")
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	if delim == '{' {
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return Fail("invalid_parameters", "Invalid JSON")
			}
			name, ok := key.(string)
			if !ok || seen[name] {
				return Fail("invalid_parameters", "Duplicate JSON field")
			}
			seen[name] = true
			if err = uniqueJSON(d, depth+1); err != nil {
				return err
			}
		}
	} else if delim == '[' {
		for d.More() {
			if err = uniqueJSON(d, depth+1); err != nil {
				return err
			}
		}
	}
	_, err = d.Token()
	return err
}
