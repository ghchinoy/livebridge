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
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"
)

var (
	timeType          = reflect.TypeFor[time.Time]()
	rawMessageType    = reflect.TypeFor[json.RawMessage]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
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
//   - `enum:"a,b,c"` (comma-separated allowed values, parsed according to the
//     field's Go type)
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
	inType := reflect.TypeFor[In]()
	isPtrInput := inType.Kind() == reflect.Pointer
	structType := inType
	if isPtrInput {
		structType = structType.Elem()
	}
	if structType.Kind() != reflect.Struct {
		return fmt.Errorf("livebridge: RegisterTyped input type must be a struct or *struct (got %s)", inType.Kind())
	}

	schema := structToJSONSchema(structType)
	reg.RegisterJSON(JSONToolSpec{
		Name:        spec.Name,
		Description: spec.Description,
		InputSchema: schema,
		Behavior:    spec.Behavior,
		Scheduling:  spec.Scheduling,
	}, func(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
		var in In
		trimmed := strings.TrimSpace(string(raw))
		if trimmed != "" && trimmed != "null" {
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, fmt.Errorf("invalid arguments for %s: %w", spec.Name, err)
			}
		}
		if isPtrInput {
			rv := reflect.ValueOf(&in).Elem()
			if rv.IsNil() {
				rv.Set(reflect.New(structType))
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
	reqSet := map[string]bool{}
	var reqOrder []string

	if t == nil || t.Kind() != reflect.Struct {
		return map[string]any{
			"type":       "object",
			"properties": props,
		}
	}

	collectStructFields(t, props, reqSet, &reqOrder, map[reflect.Type]bool{t: true})

	schema := map[string]any{
		"type":       "object",
		"properties": props,
	}
	var required []string
	for _, name := range reqOrder {
		if reqSet[name] {
			required = append(required, name)
		}
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func collectStructFields(
	t reflect.Type,
	props map[string]any,
	reqSet map[string]bool,
	reqOrder *[]string,
	visited map[reflect.Type]bool,
) {
	// First pass: direct (non-embedded) fields so outer fields take precedence
	// over shadowed embedded fields, matching encoding/json.
	var embedded []reflect.StructField
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			// Still descend into unexported anonymous structs with exported fields.
			if f.Anonymous {
				ft := derefType(f.Type)
				if ft.Kind() == reflect.Struct && !isSpecialJSONStruct(ft) {
					embedded = append(embedded, f)
				}
			}
			continue
		}
		name, explicitName, omitEmpty, skip := parseJSONFieldTag(f)
		if skip {
			continue
		}
		if f.Anonymous && !explicitName {
			ft := derefType(f.Type)
			if ft.Kind() == reflect.Struct && !isSpecialJSONStruct(ft) {
				embedded = append(embedded, f)
				continue
			}
		}
		if _, exists := props[name]; exists {
			continue
		}
		prop := typeToJSONSchema(f.Type)
		if desc := strings.TrimSpace(f.Tag.Get("description")); desc != "" {
			prop["description"] = desc
		} else if desc := strings.TrimSpace(f.Tag.Get("jsonschema_description")); desc != "" {
			prop["description"] = desc
		}
		if enumTag := strings.TrimSpace(f.Tag.Get("enum")); enumTag != "" {
			if enums := parseEnumTag(enumTag, derefType(f.Type)); len(enums) > 0 {
				prop["enum"] = enums
			}
		}
		props[name] = prop
		if !omitEmpty && f.Type.Kind() != reflect.Pointer {
			if !reqSet[name] {
				reqSet[name] = true
				*reqOrder = append(*reqOrder, name)
			}
		}
	}

	// Second pass: flatten anonymous embedded structs.
	for _, f := range embedded {
		ft := derefType(f.Type)
		if visited[ft] {
			continue
		}
		visited[ft] = true
		collectStructFields(ft, props, reqSet, reqOrder, visited)
		delete(visited, ft)
	}
}

func derefType(t reflect.Type) reflect.Type {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func isSpecialJSONStruct(t reflect.Type) bool {
	if t == timeType {
		return true
	}
	return t.Implements(textMarshalerType) || reflect.PointerTo(t).Implements(textMarshalerType)
}

func parseEnumTag(enumTag string, fieldType reflect.Type) []any {
	parts := strings.Split(enumTag, ",")
	enums := make([]any, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		switch fieldType.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			if v, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
				enums = append(enums, v)
				continue
			}
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			if v, err := strconv.ParseUint(trimmed, 10, 64); err == nil {
				enums = append(enums, v)
				continue
			}
		case reflect.Float32, reflect.Float64:
			if v, err := strconv.ParseFloat(trimmed, 64); err == nil {
				enums = append(enums, v)
				continue
			}
		case reflect.Bool:
			if v, err := strconv.ParseBool(trimmed); err == nil {
				enums = append(enums, v)
				continue
			}
		}
		enums = append(enums, trimmed)
	}
	return enums
}

func parseJSONFieldTag(f reflect.StructField) (name string, explicitName, omitEmpty, skip bool) {
	tag := f.Tag.Get("json")
	if tag == "-" {
		return "", false, false, true
	}
	if tag == "" {
		return f.Name, false, false, false
	}
	parts := strings.Split(tag, ",")
	name = strings.TrimSpace(parts[0])
	if name != "" {
		explicitName = true
	} else {
		name = f.Name
	}
	for _, opt := range parts[1:] {
		if strings.TrimSpace(opt) == "omitempty" {
			omitEmpty = true
		}
	}
	return name, explicitName, omitEmpty, false
}

func typeToJSONSchema(t reflect.Type) map[string]any {
	if t == nil {
		return map[string]any{"type": "string"}
	}
	t = derefType(t)
	if t == rawMessageType {
		return map[string]any{"type": "object"}
	}
	if t == timeType {
		return map[string]any{"type": "string", "format": "date-time"}
	}
	if t.Kind() == reflect.Struct && isSpecialJSONStruct(t) {
		return map[string]any{"type": "string"}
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
