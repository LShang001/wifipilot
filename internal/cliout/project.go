// Projection of payloads to the fields an agent asked for.

package cliout

import (
	"encoding/json"
	"sort"
	"strings"
)

// Project applies the Fields projection to an arbitrary value by round-tripping
// it through JSON. With no fields it returns v unchanged.
//
// The projection works on JSON keys, matched case-insensitively against the
// requested names. It is applied recursively: an object keeps only the
// requested keys, and every key it keeps is projected again with the same
// field set, so a nested object is projected too and every element of an
// array is projected. A nested object is therefore only reached when its own
// key is requested; asking for "ssid" does not bring a "radio" object along.
//
// A key that does not exist is simply absent from the result and is never an
// error. Arrays keep their order. A scalar, and a slice of scalars, is
// returned unchanged.
//
// A field that contains a dot is a path instead: "current.ssid" keeps only
// the ssid of the current object, and the last segment keeps its whole
// subtree. Inside an array a path is applied to every element and the
// elements without it are dropped. A path and a plain name that share a first
// segment are merged.
//
// Because the value is round-tripped through JSON, the result of a projection
// uses the JSON types (map[string]any, []any, float64, string, bool, nil)
// rather than the original Go types.
func Project(v any, fields []string) (any, error) {
	if len(fields) == 0 {
		return v, nil
	}

	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}

	var tree any
	if err := json.Unmarshal(b, &tree); err != nil {
		return nil, err
	}

	return projectNode(tree, fields), nil
}

// projectNode projects one decoded JSON value. Plain field names keep the
// recursive behaviour described on Project; a dotted name is resolved as a
// path instead and its leaf keeps the whole subtree.
func projectNode(node any, fields []string) any {
	switch n := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(fields))
		for _, field := range fields {
			if strings.Contains(field, ".") {
				continue
			}
			key, ok := matchKey(n, field)
			if !ok {
				continue
			}
			if _, seen := out[key]; seen {
				continue
			}
			out[key] = projectNode(n[key], fields)
		}
		for _, field := range fields {
			if !strings.Contains(field, ".") {
				continue
			}
			value, ok := projectPath(n, field)
			if !ok {
				continue
			}
			for key, v := range value.(map[string]any) {
				if existing, seen := out[key]; seen {
					out[key] = mergeValues(existing, v)
				} else {
					out[key] = v
				}
			}
		}
		return out
	case []any:
		out := make([]any, len(n))
		for i, item := range n {
			out[i] = projectNode(item, fields)
		}
		return out
	default:
		return node
	}
}

// projectPath resolves one dotted field against a decoded JSON value. It
// returns the wrapper that holds the leaf, so that the caller can merge it
// into the result of the plain fields. An array keeps only the elements
// that have the path.
func projectPath(node any, field string) (any, bool) {
	switch n := node.(type) {
	case map[string]any:
		head, tail, _ := strings.Cut(field, ".")
		key, ok := matchKey(n, head)
		if !ok {
			return nil, false
		}
		if tail == "" {
			return map[string]any{key: n[key]}, true
		}
		child, ok := projectPath(n[key], tail)
		if !ok {
			return nil, false
		}
		return map[string]any{key: child}, true
	case []any:
		out := make([]any, 0, len(n))
		for _, item := range n {
			v, ok := projectPath(item, field)
			if !ok {
				continue
			}
			out = append(out, v)
		}
		return out, len(out) > 0
	default:
		return nil, false
	}
}

// mergeValues combines two projected values that landed under the same key.
// Two objects are merged key by key; anything else keeps the newer value.
func mergeValues(a, b any) any {
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if !aok || !bok {
		return b
	}
	out := make(map[string]any, len(am)+len(bm))
	for k, v := range am {
		out[k] = v
	}
	for k, v := range bm {
		if existing, seen := out[k]; seen {
			out[k] = mergeValues(existing, v)
		} else {
			out[k] = v
		}
	}
	return out
}

// matchKey finds the key of m that matches field. An exact match wins; an
// otherwise case-insensitive match is resolved in sorted key order so that
// the result never depends on map iteration order.
func matchKey(m map[string]any, field string) (string, bool) {
	if _, ok := m[field]; ok {
		return field, true
	}

	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		if strings.EqualFold(k, field) {
			return k, true
		}
	}
	return "", false
}

// ParseFields splits a comma separated --fields value, trimming spaces and
// dropping empty entries. "a, b,,c" becomes ["a","b","c"].
//
// An empty or blank value yields no fields, which means "no projection".
func ParseFields(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, part)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
