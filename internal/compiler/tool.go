package compiler

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/schema"
)

const (
	maxDescription = 1024 // characters; the lowest limit among the large model APIs
	// defaultResultBytes is just below the size at which common agents stop
	// showing a result to the model.
	defaultResultBytes = 48 << 10
	maxResultBytes     = 1 << 20
)

// Tool is an operation as an agent sees it.
//
// Models fill in one flat list of arguments more reliably than nested objects.
// So the properties of path, query, headers and body are merged, provided that
// each of these sections is a plain list of properties and no name occurs
// twice. Otherwise the arguments are the sections themselves, as in Params.
type Tool struct {
	Description string
	// Input is the JSON Schema of the arguments. Output describes every
	// successful result; it is nil if nothing is certain about them.
	Input, Output                     json.RawMessage
	ReadOnly, Destructive, Idempotent bool
	MaxResultBytes                    int

	sections map[string]string // the section that each argument belongs to
	flat     bool
	needBody bool
}

func checkTool(spec domain.SchemaSpec, fail func(string, error)) {
	t := spec.Tool
	if strings.TrimSpace(t.Description) == "" || utf8.RuneCountInString(t.Description) > maxDescription {
		fail("tool.description", fmt.Errorf("must have 1 to %d characters; it is all a model knows about the operation", maxDescription))
	}
	if t.Destructive != nil && *t.Destructive && readOnly(spec) {
		fail("tool.destructive", errors.New("contradicts read_only, which is true for GET and HEAD unless set to false"))
	}
	if t.MaxResultBytes < 0 || t.MaxResultBytes > maxResultBytes {
		fail("tool.max_result_bytes", fmt.Errorf("must be between 0 and %d", maxResultBytes))
	}
}

func readOnly(spec domain.SchemaSpec) bool {
	if spec.Tool.ReadOnly != nil {
		return *spec.Tool.ReadOnly
	}
	return spec.Method == http.MethodGet || spec.Method == http.MethodHead
}

// inputSection is a part of the request and the schema that describes it.
type inputSection struct {
	name     string
	doc      map[string]any
	required bool
}

// newTool describes an operation that has compiled without problems.
func newTool(op *Operation, spec domain.SchemaSpec, fail func(string, error)) *Tool {
	t := &Tool{
		Description:    spec.Tool.Description,
		ReadOnly:       readOnly(spec),
		Idempotent:     op.repeatable,
		MaxResultBytes: cmp.Or(spec.Tool.MaxResultBytes, defaultResultBytes),
	}
	t.Destructive = !t.ReadOnly && (spec.Tool.Destructive == nil || *spec.Tool.Destructive)

	var in []inputSection
	add := func(name string, raw json.RawMessage, required bool, adapt func(map[string]any)) {
		doc, err := expand(raw)
		if err != nil {
			fail("request."+name, err)
			return
		}
		adapt(doc)
		in = append(in, inputSection{name, doc, required})
	}
	beObject := func(doc map[string]any) {
		if doc["type"] == nil {
			doc["type"] = "object" // Prepare takes nothing else
		}
	}
	if names := op.path.names; len(names) > 0 {
		raw := spec.Request.Path
		if len(raw) == 0 {
			raw = json.RawMessage(`{}`)
		}
		add("path", raw, true, func(doc map[string]any) { declareNames(doc, names) })
	}
	if v := op.querySchema; v != nil {
		add("query", spec.Request.Query, v.Validate("", map[string]any{}) != nil, beObject)
	}
	if v := op.headerSchema; v != nil {
		add("headers", spec.Request.Headers, v.Validate("", map[string]any{}) != nil, beObject)
	}
	if v := op.bodySchema; v != nil {
		t.needBody = v.Validate("", nil) != nil
		add("body", spec.Request.Body, t.needBody, func(map[string]any) {})
	}

	root := t.flatten(in)
	if t.flat = root != nil; !t.flat {
		root = t.nest(in)
	}
	var err error
	if t.Input, err = encode(root); err == nil {
		_, err = schema.Compile(t.Input)
	}
	if err != nil {
		fail("tool", fmt.Errorf("the arguments cannot be described: %w", err))
	}
	t.Output = op.describeOutput(spec)
	return t
}

// declareNames fits the schema of the path to the template, which alone
// decides what parameters there are.
func declareNames(doc map[string]any, names []string) {
	declared, _ := doc["properties"].(map[string]any)
	props, required := make(map[string]any, len(names)), make([]any, len(names))
	for i, name := range names {
		required[i] = name
		if props[name] = declared[name]; props[name] == nil {
			props[name] = map[string]any{"type": "string"} // can stand for any scalar
		}
	}
	if plain(doc) {
		doc["properties"], doc["additionalProperties"] = props, false
	}
	doc["type"], doc["required"] = "object", required
}

// structural lists the keywords that say something about an object as a whole
// and would be lost if its properties were taken out of it.
var structural = []string{
	"allOf", "anyOf", "oneOf", "not", "if", "enum", "const", "patternProperties", "propertyNames", "minProperties",
	"maxProperties", "dependentSchemas", "dependentRequired", "unevaluatedProperties",
}

// plain reports whether a schema is no more than a list of properties.
func plain(doc map[string]any) bool {
	if t := doc["type"]; t != nil && t != "object" {
		return false
	}
	if extra := doc["additionalProperties"]; extra != nil {
		if _, ok := extra.(bool); !ok {
			return false
		}
	}
	return !slices.ContainsFunc(structural, func(k string) bool { return doc[k] != nil })
}

// argumentRE is what agents accept as the name of an argument.
var argumentRE = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// flatten merges the sections into one object. It returns nil if that would
// lose or confuse something.
func (t *Tool) flatten(in []inputSection) map[string]any {
	t.sections = map[string]string{}
	props, required := map[string]any{}, []string{}
	for _, s := range in {
		own, _ := s.doc["properties"].(map[string]any)
		if len(own) == 0 || !plain(s.doc) {
			return nil
		}
		for name, sub := range own {
			if t.sections[name] != "" || !argumentRE.MatchString(name) {
				return nil
			}
			props[name], t.sections[name] = asObject(sub), s.name
		}
		names, _ := s.doc["required"].([]any)
		for _, v := range names {
			name, _ := v.(string)
			if own[name] == nil {
				return nil
			}
			required = append(required, name)
		}
	}
	return objectSchema(props, required)
}

func (t *Tool) nest(in []inputSection) map[string]any {
	t.sections = map[string]string{}
	props, required := map[string]any{}, []string{}
	for _, s := range in {
		props[s.name], t.sections[s.name] = s.doc, s.name
		if s.required {
			required = append(required, s.name)
		}
	}
	return objectSchema(props, required)
}

func objectSchema(props map[string]any, required []string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		slices.Sort(required)
		s["required"] = required
	}
	return s
}

// describeOutput returns a schema that every successful result satisfies, or
// nil. Agents check results against it, so it must not promise more than
// Response enforces.
func (o *Operation) describeOutput(spec domain.SchemaSpec) json.RawMessage {
	var root map[string]any
	switch {
	case o.projection != nil:
		props := map[string]any{}
		for name := range o.projection {
			props[name] = map[string]any{} // null if the upstream left it out
		}
		root = objectSchema(props, slices.Collect(maps.Keys(props)))
	case o.responseSchema != nil:
		doc, err := expand(spec.Response.Schema)
		if err != nil || doc["type"] != "object" {
			return nil
		}
		if props, ok := doc["properties"].(map[string]any); ok {
			for name, sub := range props {
				props[name] = asObject(sub)
			}
		}
		root = doc
	default:
		return nil
	}
	enc, err := encode(root)
	if err != nil {
		return nil
	}
	return enc
}

// Params sorts the arguments of a call into the sections of a request. It does
// not check their values; Prepare does.
func (t *Tool) Params(arguments json.RawMessage) (Params, error) {
	args := map[string]json.RawMessage{}
	if len(arguments) > 0 && json.Unmarshal(arguments, &args) != nil {
		return Params{}, domain.Invalid("arguments", "must be an object")
	}
	var unknown []domain.FieldError
	sections := map[string]map[string]json.RawMessage{}
	for _, name := range slices.Sorted(maps.Keys(args)) {
		s, ok := t.sections[name]
		if !ok {
			unknown = append(unknown, domain.FieldError{Field: name, Message: "is not an argument of this tool"})
			continue
		}
		if sections[s] == nil {
			sections[s] = map[string]json.RawMessage{}
		}
		sections[s][name] = args[name]
	}
	if len(unknown) > 0 {
		return Params{}, &domain.ValidationError{Fields: unknown}
	}
	if t.flat {
		if t.needBody && sections["body"] == nil {
			sections["body"] = map[string]json.RawMessage{}
		}
		clear(args)
		for s, fields := range sections {
			enc, err := json.Marshal(fields)
			if err != nil {
				return Params{}, domain.Invalid("arguments", "is not valid JSON")
			}
			args[s] = enc
		}
	}
	return Params{Path: args["path"], Query: args["query"], Headers: args["headers"], Body: args["body"]}, nil
}

// Explain renames the fields of a validation error from Prepare, such as
// "body/title", to the arguments that the caller of the tool knows. Other
// errors pass through.
func (t *Tool) Explain(err error) error {
	ve, ok := errors.AsType[*domain.ValidationError](err)
	if !ok || !t.flat {
		return err
	}
	fields := slices.Clone(ve.Fields)
	for i, f := range fields {
		switch section, rest, _ := strings.Cut(f.Field, "/"); section {
		case "path", "query", "headers", "body":
			fields[i].Field = cmp.Or(rest, "arguments")
		}
	}
	return &domain.ValidationError{Fields: fields}
}
