package convert

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/infracost/proto/gen/go/infracost/tree"

	"github.com/upbound/infracost-parser-crossplane/internal/mappings"
)

// projectAttributes builds a resource's tree attributes from its calibrated
// provider-internal schema: each spec names the internal key the pricing
// plugin reads, the Terraform-side source path (snake_case, possibly
// indexing into nested blocks), and the value kind. Attributes whose source
// is absent — or whose enum value is not in the calibrated map — are omitted
// so the provider falls back to its defaults.
func projectAttributes(attrs map[string]any, specs []mappings.AttrSpec) *tree.ValueObject {
	obj := &tree.ValueObject{Entries: map[string]*tree.Value{}}
	for _, spec := range specs {
		raw, path, ok := resolveSource(attrs, spec.Source)
		if !ok || raw == nil {
			continue
		}
		val := coerce(raw, spec)
		if val == nil {
			continue
		}
		fieldPath := "spec.forProvider." + path
		val.SourceFieldName = &fieldPath
		val.Flags = valueFlagReal
		obj.Entries[spec.Key] = val
	}
	return obj
}

// resolveSource walks a snake_case source path like "settings[0].disk_type"
// through the camelCase forProvider map. Upjet renders Terraform blocks as
// lists, so a path segment without an explicit index steps into element 0
// when it meets a list. Returns the value and the camelCase path taken.
func resolveSource(attrs map[string]any, source string) (any, string, bool) {
	var cur any = attrs
	var path strings.Builder
	for i, seg := range strings.Split(source, ".") {
		name := seg
		idx := -1
		if open := strings.IndexByte(seg, '['); open >= 0 {
			name = seg[:open]
			n, err := strconv.Atoi(strings.TrimSuffix(seg[open+1:], "]"))
			if err != nil {
				return nil, "", false
			}
			idx = n
		}

		m, ok := cur.(map[string]any)
		if !ok {
			return nil, "", false
		}
		key, ok := camelKeyFor(m, name)
		if !ok {
			return nil, "", false
		}
		cur = m[key]
		if i > 0 {
			path.WriteByte('.')
		}
		path.WriteString(key)

		if idx < 0 {
			// Implicit element 0: upjet renders single-block attributes as
			// one-element lists even where the internal path has no index.
			if l, isList := cur.([]any); isList {
				if len(l) == 0 {
					return nil, "", false
				}
				cur = l[0]
				path.WriteString("[0]")
			}
			continue
		}
		l, isList := cur.([]any)
		if !isList || idx >= len(l) {
			return nil, "", false
		}
		cur = l[idx]
		fmt.Fprintf(&path, "[%d]", idx)
	}
	return cur, path.String(), true
}

// camelKeyFor finds the forProvider key whose snake_case form matches the
// Terraform attribute name.
func camelKeyFor(m map[string]any, snake string) (string, bool) {
	if _, ok := m[snake]; ok {
		return snake, true
	}
	for k := range m {
		if SnakeCase(k) == snake {
			return k, true
		}
	}
	return "", false
}

// coerce converts a forProvider value to the kind the internal attribute
// expects. Returns nil when the value cannot represent the kind (the
// attribute is then omitted).
func coerce(raw any, spec mappings.AttrSpec) *tree.Value {
	v := &tree.Value{}
	switch spec.Kind {
	case "string":
		v.Value = &tree.Value_StringValue{StringValue: fmt.Sprintf("%v", raw)}
	case "int":
		n, ok := toInt(raw)
		if !ok {
			return nil
		}
		v.Value = &tree.Value_IntValue{IntValue: n}
	case "double":
		f, ok := toFloat(raw)
		if !ok {
			return nil
		}
		v.Value = &tree.Value_DoubleValue{DoubleValue: f}
	case "bool":
		switch x := raw.(type) {
		case bool:
			v.Value = &tree.Value_BoolValue{BoolValue: x}
		case string:
			// Presence semantics: the parser derives booleans like
			// "high_availability" from a string field being set.
			v.Value = &tree.Value_BoolValue{BoolValue: x != ""}
		default:
			return nil
		}
	case "enum":
		s, ok := raw.(string)
		if !ok {
			return nil
		}
		e, ok := spec.Enum[s]
		if !ok {
			return nil
		}
		v.Value = &tree.Value_EnumValue{EnumValue: e}
	case "list":
		l, ok := raw.([]any)
		if !ok {
			return nil
		}
		list := &tree.ValueList{}
		for i, item := range l {
			list.Values = append(list.Values, toValue(item, fmt.Sprintf("%s[%d]", spec.Source, i)))
		}
		v.Value = &tree.Value_ListValue{ListValue: list}
	default:
		return nil
	}
	return v
}

func toInt(raw any) (int64, bool) {
	switch x := raw.(type) {
	case int:
		return int64(x), true
	case int64:
		return x, true
	case float64:
		return int64(x), true
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func toFloat(raw any) (float64, bool) {
	switch x := raw.(type) {
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case float64:
		return x, true
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	default:
		return 0, false
	}
}
