package compiler

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/R-zin/Loom/internal/schema"
)

const draft = "https://json-schema.org/draft/2020-12/schema"

var errGrows = errors.New("is too large to be published as a tool, with its references resolved")

// expand rewrites a schema for agents. What they get is JSON Schema and nothing
// else, since some reject keywords they do not know. References are replaced by
// copies of what they point to, since many do not follow them. Where a schema
// contains itself, the copy ends with a note; that is good enough for a model,
// and the real schema still decides what is valid.
func expand(raw json.RawMessage) (map[string]any, error) {
	v, err := schema.Decode(raw)
	if err != nil {
		return nil, err
	}
	if root, ok := v.(map[string]any); ok {
		if d := root["$schema"]; d != nil && d != draft && d != draft+"#" {
			return nil, errors.New("must use JSON Schema draft 2020-12 to be published as a tool")
		}
		delete(root, "$id")
	}
	e := expander{root: v, left: schema.MaxBytes, open: map[string]bool{"#": true}}
	out, err := e.schema(v)
	return asObject(out), err
}

type expander struct {
	root any
	// left is how many bytes the copy may still take up. Without a limit, a few
	// references to references would fill the memory.
	left int
	open map[string]bool // references that are being replaced
}

// schema copies one schema and everything inside it. It has to know which
// keywords hold schemas: {"default": {"$ref": "#"}} is data, whereas
// {"properties": {"default": {"$ref": "#"}}} is not.
func (e *expander) schema(v any) (any, error) {
	if e.left -= len(`{}`); e.left < 0 {
		return nil, errGrows
	}
	in, ok := v.(map[string]any)
	if !ok {
		return v, nil // true or false
	}
	out := make(map[string]any, len(in))
	for _, keyword := range slices.Sorted(maps.Keys(in)) {
		e.left -= len(keyword)
		val, err := in[keyword], error(nil)
		switch keyword {
		case "$id":
			err = errors.New("must not have an $id inside to be published as a tool") // it redirects references
		case "additionalProperties", "contains", "contentSchema", "else", "if", "items", "not", "propertyNames", "then",
			"unevaluatedItems", "unevaluatedProperties":
			val, err = e.schema(val)
		case "allOf", "anyOf", "oneOf", "prefixItems":
			list, _ := val.([]any)
			list = slices.Clone(list)
			for i := 0; i < len(list) && err == nil; i++ {
				list[i], err = e.schema(list[i])
			}
			val = list
		case "dependentSchemas", "patternProperties", "properties":
			named, _ := val.(map[string]any)
			named = maps.Clone(named)
			for _, name := range slices.Sorted(maps.Keys(named)) {
				e.left -= len(name)
				if named[name], err = e.schema(named[name]); err != nil {
					break
				}
			}
			val = named
		case "const", "contentEncoding", "contentMediaType", "default", "dependentRequired", "deprecated", "description", "enum",
			"examples", "exclusiveMaximum", "exclusiveMinimum", "format", "maxContains", "maxItems", "maxLength", "maxProperties",
			"maximum", "minContains", "minItems", "minLength", "minProperties", "minimum", "multipleOf", "pattern", "readOnly",
			"required", "title", "type", "uniqueItems", "writeOnly":
			var enc []byte
			enc, err = encode(val)
			if e.left -= len(enc); e.left < 0 {
				err = errGrows
			}
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		out[keyword] = val
	}
	if out["type"] == "array" && out["items"] == nil && out["prefixItems"] == nil {
		out["items"] = map[string]any{} // says nothing new, but some agents insist
	}
	if ref, ok := in["$ref"].(string); ok {
		return e.replace(ref, out)
	}
	return out, nil
}

var annotations = []string{"title", "description", "default", "examples", "deprecated", "readOnly", "writeOnly"}

// replace returns what a reference points to, combined with the keywords that
// stand next to it.
func (e *expander) replace(ref string, beside map[string]any) (any, error) {
	path, err := url.PathUnescape(strings.TrimPrefix(ref, "#"))
	if err != nil || !strings.HasPrefix(ref, "#") {
		return nil, fmt.Errorf("must not refer to %q to be published as a tool; use $defs", ref)
	}
	p, err := schema.ParsePointer(path)
	if err != nil {
		return nil, fmt.Errorf("refers to %q, which %w", ref, err)
	}
	target, ok := p.Lookup(e.root)
	if !ok {
		return nil, fmt.Errorf("refers to %q, which does not exist", ref)
	}
	var out map[string]any
	if e.open[ref] {
		out = map[string]any{"description": "Same structure as above, nested."}
		if asObject(target)["type"] == "object" {
			out["type"] = "object"
		}
	} else {
		e.open[ref] = true
		v, err := e.schema(target)
		delete(e.open, ref)
		if err != nil {
			return nil, err
		}
		out = asObject(v)
	}
	for keyword := range beside {
		if !slices.Contains(annotations, keyword) {
			return map[string]any{"allOf": []any{out, beside}}, nil
		}
	}
	maps.Copy(out, beside)
	return out, nil
}

// asObject spells out a boolean schema. Many agents reject a tool, and every
// other tool along with it, if the schema of an argument is not an object.
func asObject(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	if v == false {
		return map[string]any{"not": map[string]any{}}
	}
	return map[string]any{}
}
