package sdk

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"unicode"

	"github.com/rustyrien/ikctl/sdk/registry"
)

// readOnlyFields are object fields that are never part of a create/update
// input. They are dropped when the input type cannot be introspected.
var readOnlyFields = map[string]bool{
	"id": true, "createdAt": true, "updatedAt": true, "createdBy": true, "updatedBy": true,
	"creator": true, "state": true, "status": true, "revisionNumber": true, "outputs": true,
	"abstract": true, "drift": true,
}

// EditTemplate returns the update input for obj, ready to be edited and
// passed to Update (keys are snake_case, as in manifests).
//
// When the server allows schema introspection, the fields of the kind's update
// input type are filled from obj. Otherwise the input is derived from obj
// itself: read-only fields are dropped and relations are turned into ids
// ("template { id }" becomes template_id, "parents [{ id }]" a list of ids).
// The fallback may contain fields the server does not accept, so send only
// what changed (see ChangedFields).
//
// obj should be fetched with the kind's describe fields (Get or GetByName).
func (e *EntityClient) EditTemplate(ctx context.Context, obj Object) (map[string]any, error) {
	if err := e.require(registry.VerbUpdate); err != nil {
		return nil, err
	}
	return e.inputFrom(ctx, e.kind.UpdateInputType(), obj), nil
}

// CreateTemplate returns a create input to fill in (keys are snake_case).
//
// If from is not nil, its values are copied as in EditTemplate, so a new
// object can be created from an existing one; the name is kept and should be
// changed. With a nil from, every input field is listed with an empty value,
// which needs schema introspection; without it only name and description are
// returned.
func (e *EntityClient) CreateTemplate(ctx context.Context, from Object) (map[string]any, error) {
	if err := e.require(registry.VerbCreate); err != nil {
		return nil, err
	}
	if from != nil {
		return e.inputFrom(ctx, e.kind.CreateInputType(), from), nil
	}
	info, err := e.c.Schema.Type(ctx, e.kind.CreateInputType())
	if err != nil {
		out := map[string]any{"description": ""}
		if e.kind.NamePath != "" {
			out[ToSnake(e.kind.NamePath)] = ""
		}
		return out, nil //nolint:nilerr // introspection is optional
	}
	out := make(map[string]any, len(info.InputFields))
	for _, f := range info.InputFields {
		out[ToSnake(f.Name)] = zeroValue(f.Type)
	}
	return out, nil
}

// inputFrom builds an input of the named type from obj.
func (e *EntityClient) inputFrom(ctx context.Context, inputType string, obj Object) map[string]any {
	info, err := e.c.Schema.Type(ctx, inputType)
	if err != nil || len(info.InputFields) == 0 {
		return deriveInput(obj, true)
	}
	derived := deriveInput(obj, false)
	out := make(map[string]any, len(info.InputFields))
	for _, f := range info.InputFields {
		key := ToSnake(f.Name)
		if v, ok := derived[key]; ok {
			out[key] = v
		}
	}
	return out
}

// deriveInput converts an object into snake_case input keys, optionally
// dropping fields that are never part of an input.
func deriveInput(obj Object, dropReadOnly bool) map[string]any {
	out := make(map[string]any, len(obj))
	for k, v := range obj {
		if dropReadOnly && (readOnlyFields[k] || strings.HasSuffix(k, "Count")) {
			continue
		}
		switch val := v.(type) {
		case map[string]any:
			if id, ok := val["id"]; ok {
				if !strings.HasSuffix(k, "Id") {
					k += "Id"
				}
				out[ToSnake(k)] = id
				continue
			}
		case []any:
			if ids, ok := idList(val); ok {
				out[ToSnake(k)] = ids
				continue
			}
		}
		out[ToSnake(k)] = v
	}
	return out
}

// idList returns the ids of a non-empty list of objects that all have an id.
func idList(items []any) ([]any, bool) {
	if len(items) == 0 {
		return items, false
	}
	ids := make([]any, 0, len(items))
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			return nil, false
		}
		id, ok := m["id"]
		if !ok {
			return nil, false
		}
		ids = append(ids, id)
	}
	return ids, true
}

func zeroValue(t *TypeRef) any {
	for t != nil && t.Kind == "NON_NULL" {
		t = t.OfType
	}
	if t == nil {
		return nil
	}
	if t.Kind == "LIST" {
		return []any{}
	}
	switch t.Name {
	case "String", "UUID", "ID":
		return ""
	case "Boolean":
		return false
	case "Int", "Float":
		return 0
	}
	return nil
}

// ChangedFields returns the top-level keys of edited whose values differ from
// orig (after normalizing both through JSON, so 1 and 1.0 are equal). Keys
// removed in edited are ignored: an update cannot unset them.
func ChangedFields(orig, edited map[string]any) map[string]any {
	o, ed := normalize(orig), normalize(edited)
	out := map[string]any{}
	for k, v := range ed {
		if ov, ok := o[k]; !ok || !reflect.DeepEqual(ov, v) {
			out[k] = edited[k]
		}
	}
	return out
}

func normalize(m map[string]any) map[string]any {
	var out map[string]any
	data, err := json.Marshal(m)
	if err != nil || json.Unmarshal(data, &out) != nil {
		return m
	}
	return out
}

// ToSnake converts camelCase to snake_case. snake_case is returned unchanged.
func ToSnake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
