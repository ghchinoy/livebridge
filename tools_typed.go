// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package livebridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// TypedToolSpec configures a typed server-side tool registered via
// [RegisterTypedSpec].
type TypedToolSpec struct {
	Name        string
	Description string
	// Behavior optionally sets Declaration.Behavior ("BLOCKING" or "NON_BLOCKING").
	Behavior string
	// Scheduling optionally sets FunctionResponse.Scheduling ("WHEN_IDLE",
	// "INTERRUPT", or "SILENT").
	Scheduling string
}

// RegisterTyped registers a typed Go server tool on reg using stdlib reflection
// over In's struct fields to derive its JSON Schema automatically (zero
// third-party schema dependencies). Supported field tags:
//
//   - `json:"field_name,omitempty"` (fields without omitempty and non-pointer
//     types are added to "required"; `json:"-"` skips the field)
//   - `description:"..."` or `jsonschema_description:"..."`
//   - `enum:"a,b,c"` (comma-separated allowed string values)
//
// Incoming arguments are unmarshaled into In, and Out is marshaled to JSON
// (non-object outputs are wrapped automatically as {"result": value}).
func RegisterTyped[In any, Out any](
	reg *FuncRegistry,
	name, description string,
	fn func(ctx context.Context, in In) (Out, error),
) error {
	return RegisterTypedSpec(reg, TypedToolSpec{
		Name:        name,
		Description: description,
	}, fn)
}

// RegisterTypedSpec registers a typed Go server tool with full [TypedToolSpec]
// metadata (including NON_BLOCKING behavior and response scheduling).
func RegisterTypedSpec[In any, Out any](
	reg *FuncRegistry,
	spec TypedToolSpec,
	fn func(ctx context.Context, in In) (Out, error),
) error {
	if reg == nil {
		return errors.New("livebridge: RegisterTyped requires a non-nil FuncRegistry")
	}
	if fn == nil {
		return errors.New("livebridge: RegisterTyped requires a non-nil handler")
	}
	if strings.TrimSpace(spec.Name) == "" {
		return errors.New("livebridge: RegisterTyped requires a non-empty tool name")
	}
	var zero In
	t := reflect.TypeOf(zero)
	if t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t != nil && t.Kind() != reflect.Struct {
		return fmt.Errorf("livebridge: RegisterTyped input type must be a struct (got %s)", t.Kind())
	}

	schema := structToJSONSchema(t)
	reg.RegisterJSON(JSONToolSpec{
		Name:        spec.Name,
		Description: spec.Description,
		InputSchema: schema,
		Behavior:    spec.Behavior,
		Scheduling:  spec.Scheduling,
	}, func(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
		var in In
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, fmt.Errorf("invalid arguments for %s: %w", spec.Name, err)
			}
		}
		out, err := fn(ctx, in)
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(out)
		if err != nil {
			return nil, fmt.Errorf("marshal output for %s: %w", spec.Name, err)
		}
		return encoded, nil
	})
	return nil
}

func structToJSONSchema(t reflect.Type) map[string]any {
	props := map[string]any{}
	var required []string

	if t == nil || t.Kind() != reflect.Struct {
		return map[string]any{
			"type":       "object",
			"properties": props,
		}
	}

	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, omitEmpty, skip := parseJSONFieldTag(f)
		if skip {
			continue
		}
		prop := typeToJSONSchema(f.Type)
		if desc := strings.TrimSpace(f.Tag.Get("description")); desc != "" {
			prop["description"] = desc
		} else if desc := strings.TrimSpace(f.Tag.Get("jsonschema_description")); desc != "" {
			prop["description"] = desc
		}
		if enumTag := strings.TrimSpace(f.Tag.Get("enum")); enumTag != "" {
			parts := strings.Split(enumTag, ",")
			enums := make([]any, 0, len(parts))
			for _, p := range parts {
				if trimmed := strings.TrimSpace(p); trimmed != "" {
					enums = append(enums, trimmed)
				}
			}
			if len(enums) > 0 {
				prop["enum"] = enums
			}
		}
		props[name] = prop
		if !omitEmpty && f.Type.Kind() != reflect.Pointer {
			required = append(required, name)
		}
	}

	schema := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func parseJSONFieldTag(f reflect.StructField) (name string, omitEmpty, skip bool) {
	tag := f.Tag.Get("json")
	if tag == "-" {
		return "", false, true
	}
	if tag == "" {
		return f.Name, false, false
	}
	parts := strings.Split(tag, ",")
	name = strings.TrimSpace(parts[0])
	if name == "" {
		name = f.Name
	}
	for _, opt := range parts[1:] {
		if strings.TrimSpace(opt) == "omitempty" {
			omitEmpty = true
		}
	}
	return name, omitEmpty, false
}

func typeToJSONSchema(t reflect.Type) map[string]any {
	if t == nil {
		return map[string]any{"type": "string"}
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice, reflect.Array:
		return map[string]any{
			"type":  "array",
			"items": typeToJSONSchema(t.Elem()),
		}
	case reflect.Struct:
		return structToJSONSchema(t)
	case reflect.Map:
		return map[string]any{"type": "object"}
	default:
		return map[string]any{"type": "string"}
	}
}
