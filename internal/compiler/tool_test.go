package compiler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/schema"
)

func published(method, path string, req domain.RequestSchema) domain.SchemaSpec {
	return domain.SchemaSpec{Method: method, Path: path, Request: req, Tool: &domain.Tool{Description: "Does things."}}
}

func compact(t *testing.T, raw []byte) string {
	t.Helper()
	v, err := schema.Decode(raw)
	if err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	b, err := encode(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestToolArguments(t *testing.T) {
	const (
		closed = `"additionalProperties":false,`
		same   = `{"description":"Same structure as above, nested.","type":"object"}`
		m      = `{"properties":{"next":` + same + `},"type":"object"}`
		n      = `{"properties":{"next":{"anyOf":[` + same + `,{"type":"null"}]}},"type":"object"}`
	)
	for name, tc := range map[string]struct {
		path  string
		req   domain.RequestSchema
		input string // the schema shown to agents
		args  string
		want  Params
	}{
		"none": {"/x", domain.RequestSchema{},
			`{` + closed + `"properties":{},"type":"object"}`, ``, Params{}},
		"path without a schema": {"/a/{id}/{rest...}", domain.RequestSchema{},
			`{` + closed + `"properties":{"id":{"type":"string"},"rest":{"type":"string"}},"required":["id","rest"],"type":"object"}`,
			`{"id":7,"rest":"b/c"}`, Params{Path: raw(`{"id":7,"rest":"b/c"}`)}},
		"flat": {"/a/{id}", domain.RequestSchema{
			Path:    raw(`{"properties":{"id":{"type":"integer"},"gone":{}}}`),
			Query:   raw(`{"required":["q"],"properties":{"q":{"type":"string"},"n":true}}`),
			Headers: raw(`{"type":"object","properties":{"X-Trace":{"type":"string"}}}`),
			Body:    raw(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","title":"T","required":["body"],"properties":{"body":{"type":"array"}}}`),
		},
			`{` + closed + `"properties":{"X-Trace":{"type":"string"},"body":{"items":{},"type":"array"},"id":{"type":"integer"},"n":{},"q":{"type":"string"}},"required":["body","id","q"],"type":"object"}`,
			`{"id":1,"q":"<b>","X-Trace":"t","body":[1.10]}`,
			Params{Path: raw(`{"id":1}`), Query: raw(`{"q":"<b>"}`), Headers: raw(`{"X-Trace":"t"}`), Body: raw(`{"body":[1.10]}`)}},
		"same name twice": {"/a/{id}", domain.RequestSchema{
			Query: raw(`{"properties":{"id":{}}}`),
			Body:  raw(`{"type":"object","properties":{"id":{"type":"integer"}}}`),
		},
			`{` + closed + `"properties":{"body":{"properties":{"id":{"type":"integer"}},"type":"object"},` +
				`"path":{` + closed + `"properties":{"id":{"type":"string"}},"required":["id"],"type":"object"},` +
				`"query":{"properties":{"id":{}},"type":"object"}},"required":["body","path"],"type":"object"}`,
			`{"path":{"id":"1"},"body":{"id":2}}`, Params{Path: raw(`{"id":"1"}`), Body: raw(`{"id":2}`)}},
		"not a list of properties": {"/a", domain.RequestSchema{Body: raw(`{"oneOf":[{"type":"string"},{"type":"null"}]}`)},
			`{` + closed + `"properties":{"body":{"oneOf":[{"type":"string"},{"type":"null"}]}},"type":"object"}`,
			`{"body":"x"}`, Params{Body: raw(`"x"`)}},
		"anything goes": {"/a", domain.RequestSchema{Query: raw(`true`)},
			`{` + closed + `"properties":{"query":{"type":"object"}},"type":"object"}`,
			`{"query":{"a":1}}`, Params{Query: raw(`{"a":1}`)}},
		"names agents reject": {"/a", domain.RequestSchema{Query: raw(`{"properties":{"filter[a]":{}}}`)},
			`{` + closed + `"properties":{"query":{"properties":{"filter[a]":{}},"type":"object"}},"type":"object"}`,
			`{"query":{"filter[a]":1}}`, Params{Query: raw(`{"filter[a]":1}`)}},
		"required but not declared": {"/a", domain.RequestSchema{Body: raw(`{"type":"object","properties":{"a":{}},"required":["a","b"]}`)},
			`{` + closed + `"properties":{"body":{"properties":{"a":{}},"required":["a","b"],"type":"object"}},"required":["body"],"type":"object"}`,
			`{"body":{"a":1,"b":2}}`, Params{Body: raw(`{"a":1,"b":2}`)}},
		"path that rules out strings": {"/a/{id}", domain.RequestSchema{Path: raw(`{"additionalProperties":{"type":"integer"}}`)},
			`{` + closed + `"properties":{"path":{"additionalProperties":{"type":"integer"},"required":["id"],"type":"object"}},"required":["path"],"type":"object"}`,
			`{"path":{"id":1}}`, Params{Path: raw(`{"id":1}`)}},
		"references": {"/a", domain.RequestSchema{Body: raw(`{"$ref":"#/components/A~1%42","components":{"A/B":{"type":"object","properties":{
				"note":{"$ref":"#/$defs/s","description":"n"},"short":{"$ref":"#/$defs/s","maxLength":3}}}},"$defs":{"s":{"type":"string","description":"s"}}}`)},
			`{` + closed + `"properties":{"note":{"description":"n","type":"string"},"short":{"allOf":[{"description":"s","type":"string"},{"maxLength":3}]}},"type":"object"}`,
			`{"note":"x"}`, Params{Body: raw(`{"note":"x"}`)}},
		"recursion": {"/a", domain.RequestSchema{Body: raw(`{"type":"object","properties":{"and":{"type":"array","items":{"$ref":"#"}},"is":{"$ref":"#/$defs/v"}},
				"$defs":{"v":{"type":["array","null"],"items":{"$ref":"#/$defs/v"}}}}`)},
			`{` + closed + `"properties":{"and":{"items":` + same + `,"type":"array"},` +
				`"is":{"items":{"description":"Same structure as above, nested."},"type":["array","null"]}},"type":"object"}`,
			`{"and":[{"and":[]}]}`, Params{Body: raw(`{"and":[{"and":[]}]}`)}},
		// What replaces one reference must not get in the way of the next.
		"references into a recursion": {"/a", domain.RequestSchema{Body: raw(`{"type":"object","properties":{
				"a":{"$ref":"#/$defs/m"},"b":{"$ref":"#/$defs/m/properties/next"},
				"c":{"$ref":"#/$defs/n"},"d":{"$ref":"#/$defs/n/properties/next/anyOf/0"}},"$defs":{
				"m":{"type":"object","properties":{"next":{"$ref":"#/$defs/m"}}},
				"n":{"type":"object","properties":{"next":{"anyOf":[{"$ref":"#/$defs/n"},{"type":"null"}]}}}}}`)},
			`{` + closed + `"properties":{"a":` + m + `,"b":` + m + `,"c":` + n + `,"d":` + n + `},"type":"object"}`,
			`{"b":{"next":{}}}`, Params{Body: raw(`{"b":{"next":{}}}`)}},
		"lookalikes are data": {"/a", domain.RequestSchema{Body: raw(`{"type":"object","properties":{"$ref":{"type":"string"},"x-mcp-header":{"default":{"$ref":"#/no","$id":1},"enum":[{"$ref":"#/no"}]}}}`)},
			`{` + closed + `"properties":{"body":{"properties":{"$ref":{"type":"string"},"x-mcp-header":{"default":{"$id":1,"$ref":"#/no"},"enum":[{"$ref":"#/no"}]}},"type":"object"}},"required":["body"],"type":"object"}`,
			`{"body":{}}`, Params{Body: raw(`{}`)}},
		"only JSON Schema": {"/a", domain.RequestSchema{Body: raw(`{"$id":"https://a.test/b","$comment":"c","type":"object","discriminator":{"$ref":"#/no"},
				"properties":{"a":{"type":"string","nullable":true,"x-mcp-header":"A","$anchor":"n","examples":["x"]}}}`)},
			`{` + closed + `"properties":{"a":{"examples":["x"],"type":"string"}},"type":"object"}`, `{"a":"x"}`, Params{Body: raw(`{"a":"x"}`)}},
		"body that must be there": {"/a", domain.RequestSchema{Body: raw(`{"type":"object","properties":{"a":{}}}`)},
			`{` + closed + `"properties":{"a":{}},"type":"object"}`, `{}`, Params{Body: raw(`{}`)}},
		"body that need not be": {"/a", domain.RequestSchema{Body: raw(`{"properties":{"a":{}}}`)},
			`{` + closed + `"properties":{"a":{}},"type":"object"}`, `null`, Params{}},
	} {
		o := op(t, published("POST", tc.path, tc.req))
		if got := string(o.Tool().Input); got != tc.input {
			t.Errorf("%s: input\n got %s\nwant %s", name, got, tc.input)
		}
		got, err := o.Tool().Params(raw(tc.args))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, part := range [][2]json.RawMessage{{got.Path, tc.want.Path}, {got.Query, tc.want.Query}, {got.Headers, tc.want.Headers}, {got.Body, tc.want.Body}} {
			if (len(part[0]) == 0) != (len(part[1]) == 0) || (len(part[0]) > 0 && compact(t, part[0]) != string(part[1])) {
				t.Errorf("%s: params\n got %s\nwant %s", name, part[0], part[1])
			}
		}
		if _, err := o.Prepare(got); err != nil {
			t.Errorf("%s: the operation refuses its own tool's arguments: %v", name, err)
		}
	}
}

func TestToolErrorsNameTheArgument(t *testing.T) {
	flat := published("POST", "/a/{id}", domain.RequestSchema{
		Path: raw(`{"properties":{"id":{"type":"integer"}}}`),
		Body: raw(`{"type":"object","required":["title"],"properties":{"title":{"type":"string"},"tags":{"type":"array","items":{"type":"string"}}}}`),
	})
	nested := published("POST", "/a/{id}", domain.RequestSchema{Body: raw(`{"type":"object","properties":{"id":{"type":"string"}}}`)})
	for _, tc := range []struct {
		spec domain.SchemaSpec
		args string
		want string
	}{
		{flat, `{"id":"x","title":"t"}`, "id"},
		{flat, `{"title":"t"}`, "id"},
		{flat, `{"id":1}`, "arguments"}, // the title is missing
		{flat, `{"id":1,"title":"t","tags":["a",2]}`, "tags/1"},
		{flat, `{"id":1,"title":"t","body":{},"zzz":1}`, "body,zzz"},
		{flat, `{"path":{"id":1}}`, "path"},
		{flat, `[]`, "arguments"},
		{nested, `{"path":{"id":"1"},"body":{"id":2}}`, "body/id"},
		{nested, `{"path":{"id":"1"},"body":{},"query":{}}`, "query"},
	} {
		o := op(t, tc.spec)
		p, err := o.Tool().Params(raw(tc.args))
		if err == nil {
			_, err = o.Prepare(p)
			err = o.Tool().Explain(err)
		}
		var got []string
		if ve, ok := errors.AsType[*domain.ValidationError](err); ok {
			for _, f := range ve.Fields {
				got = append(got, f.Field)
			}
		}
		if strings.Join(got, ",") != tc.want {
			t.Errorf("%s: errors in %q (%v), want %s", tc.args, got, err, tc.want)
		}
	}
	if err := op(t, flat).Tool().Explain(io.EOF); !errors.Is(err, io.EOF) {
		t.Errorf("another error became %v", err)
	}
}

func TestToolIsRefused(t *testing.T) {
	yes := true
	body := func(s string) func(*domain.SchemaSpec) {
		return func(spec *domain.SchemaSpec) { spec.Request.Body = raw(s) }
	}
	// Each definition doubles the previous one.
	bomb := `{"$ref":"#/$defs/d","$defs":{"a":{"type":"string"}`
	for _, c := range "bcdefghijklmnopqrstuvwxyz" {
		bomb += `,"` + string(c) + `":{"properties":{"l":{"$ref":"#/$defs/` + string(c-1) + `"},"r":{"$ref":"#/$defs/` + string(c-1) + `"}}}`
	}
	bomb = strings.Replace(bomb, "/d\"", "/z\"", 1) + `}}`
	// A hundred copies of something large.
	copies := func(large string) string {
		s := `{"$defs":{"a":` + large + `},"properties":{"p":{}`
		for i := range 100 {
			s += fmt.Sprintf(`,"p%d":{"$ref":"#/$defs/a"}`, i)
		}
		return s + `}}`
	}
	long := `"` + strings.Repeat("x", 100_000) + `"`
	for name, tc := range map[string]struct {
		change func(*domain.SchemaSpec)
		field  string
	}{
		"no description":         {func(s *domain.SchemaSpec) { s.Tool.Description = " \n" }, "tool.description"},
		"long description":       {func(s *domain.SchemaSpec) { s.Tool.Description = strings.Repeat("é", 1025) }, "tool.description"},
		"contradiction":          {func(s *domain.SchemaSpec) { s.Tool.ReadOnly, s.Tool.Destructive = &yes, &yes }, "tool.destructive"},
		"negative limit":         {func(s *domain.SchemaSpec) { s.Tool.MaxResultBytes = -1 }, "tool.max_result_bytes"},
		"huge limit":             {func(s *domain.SchemaSpec) { s.Tool.MaxResultBytes = 1<<20 + 1 }, "tool.max_result_bytes"},
		"old draft":              {body(`{"$schema":"http://json-schema.org/draft-07/schema#","type":"object"}`), "request.body"},
		"inner id":               {body(`{"items":{"$id":"https://a.test/b"}}`), "request.body"},
		"reference to an anchor": {body(`{"properties":{"a":{"$ref":"#x"}},"$defs":{"x":{"$anchor":"x"}}}`), "request.body"},
		"reference by full name": {body(`{"properties":{"a":{"$ref":"schema#/$defs/x"}},"$defs":{"x":{}}}`), "request.body"},
		"exponential growth":     {body(bomb), "request.body"},
		"copies of a long value": {body(copies(`{"enum":[` + long + `]}`)), "request.body"},
		"copies of a long name":  {body(copies(`{"properties":{` + long + `:{}}}`)), "request.body"},
		"both at once": {func(s *domain.SchemaSpec) {
			s.Tool.Description, s.Request.Body = "", raw(`{"type":7}`)
		}, "request.body,tool.description"},
	} {
		spec := published("POST", "/x", domain.RequestSchema{})
		tc.change(&spec)
		_, err := New(1 << 20).Compile(spec)
		ve, ok := errors.AsType[*domain.ValidationError](err)
		if !ok {
			t.Errorf("%s: got %v", name, err)
			continue
		}
		var fields []string
		for _, f := range ve.Fields {
			fields = append(fields, f.Field)
		}
		if got := strings.Join(fields, ","); got != tc.field {
			t.Errorf("%s: %v, want a problem with %s", name, err, tc.field)
		}
		// None of it matters to an operation that is not published.
		if spec.Tool = nil; name != "both at once" {
			if o, err := New(1 << 20).Compile(spec); err != nil || o.Tool() != nil {
				t.Errorf("%s, unpublished: %v", name, err)
			}
		}
	}
	spec := published("GET", "/x", domain.RequestSchema{})
	spec.Tool.Description = strings.Repeat("é", 1024)
	op(t, spec)
}

func TestToolHints(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		method                            string
		readOnly, destructive, idempotent *bool // as configured
		want                              [3]bool
	}{
		{"GET", nil, nil, nil, [3]bool{true, false, true}},
		{"HEAD", nil, nil, nil, [3]bool{true, false, true}},
		{"POST", nil, nil, nil, [3]bool{false, true, false}},
		{"PATCH", nil, nil, nil, [3]bool{false, true, false}},
		{"PUT", nil, nil, nil, [3]bool{false, true, true}},
		{"DELETE", nil, nil, nil, [3]bool{false, true, true}},
		{"POST", &yes, nil, &yes, [3]bool{true, false, true}}, // a search
		{"POST", nil, &no, nil, [3]bool{false, false, false}}, // only ever adds
		{"GET", &no, &yes, &no, [3]bool{false, true, false}},  // a GET with a side effect
	} {
		spec := published(tc.method, "/x", domain.RequestSchema{})
		spec.Tool.ReadOnly, spec.Tool.Destructive, spec.Idempotent = tc.readOnly, tc.destructive, tc.idempotent
		tool := op(t, spec).Tool()
		if got := [3]bool{tool.ReadOnly, tool.Destructive, tool.Idempotent}; got != tc.want {
			t.Errorf("%+v: got %v", tc, got)
		}
		if tool.MaxResultBytes != 48<<10 {
			t.Errorf("default limit = %d", tool.MaxResultBytes)
		}
	}
}

func TestToolOutput(t *testing.T) {
	for name, tc := range map[string]struct {
		resp domain.ResponseSpec
		want string
	}{
		"unknown":    {domain.ResponseSpec{}, ""},
		"projection": {domain.ResponseSpec{Projection: map[string]string{"b": "/x", "a": ""}, Schema: raw(`{"type":"array"}`)}, `{"additionalProperties":false,"properties":{"a":{},"b":{}},"required":["a","b"],"type":"object"}`},
		"object":     {domain.ResponseSpec{Schema: raw(`{"type":"object","required":["a"],"properties":{"a":{"$ref":"#/$defs/x"},"b":true},"$defs":{"x":{"type":"string"}}}`)}, `{"properties":{"a":{"type":"string"},"b":{}},"required":["a"],"type":"object"}`},
		"array":      {domain.ResponseSpec{Schema: raw(`{"type":"array"}`)}, ""},
		"no type":    {domain.ResponseSpec{Schema: raw(`{"required":["a"]}`)}, ""},
		"old draft":  {domain.ResponseSpec{Schema: raw(`{"$schema":"http://json-schema.org/draft-07/schema#","type":"object"}`)}, ""},
	} {
		spec := published("GET", "/x", domain.RequestSchema{})
		spec.Response = tc.resp
		if got := string(op(t, spec).Tool().Output); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, tc.want)
		}
	}
}

func TestToolCallReachesTheRequest(t *testing.T) {
	o := op(t, published("POST", "/repos/{repo}/issues", domain.RequestSchema{
		Query: raw(`{"properties":{"notify":{"type":"boolean"}}}`),
		Body:  raw(`{"type":"object","required":["title"],"properties":{"title":{"type":"string"},"id":{"type":"integer"}}}`),
	}))
	p, err := o.Tool().Params(raw(`{"repo":"a b","notify":true,"title":"x","id":9007199254740993}`))
	if err != nil {
		t.Fatal(err)
	}
	req := build(t, o, p, bearerTarget("https://api.test"))
	body, _ := io.ReadAll(req.Body)
	if got := req.URL.String() + " " + string(body); got != `https://api.test/repos/a%20b/issues?notify=true {"id":9007199254740993,"title":"x"}` {
		t.Errorf("got %s", got)
	}
}

// generator makes small random schemas and values that often match.
type generator struct{ *rand.Rand }

func (g generator) schema(depth int, refs ...string) any {
	if depth == 0 {
		return []any{
			true, false, map[string]any{}, map[string]any{"type": "integer", "minimum": g.IntN(3)}, map[string]any{"type": "array"},
			map[string]any{"type": "string", "minLength": g.IntN(3)}, map[string]any{"enum": []any{1, "a", nil}}, map[string]any{"type": "object"},
		}[g.IntN(8)]
	}
	sub := func() any { return g.schema(depth-1, refs...) }
	switch n := g.IntN(9); {
	case n < 3 && len(refs) > 0:
		s := map[string]any{"$ref": "#/$defs/" + refs[g.IntN(len(refs))]}
		switch n {
		case 0:
			s["description"] = "x"
		case 1:
			s["maxLength"], s["maximum"] = 1, 1
		}
		return s
	case n < 5:
		return map[string]any{[]string{"allOf", "anyOf", "oneOf"}[g.IntN(3)]: []any{sub(), sub()}}
	case n < 6:
		return map[string]any{"not": sub()}
	case n < 7:
		return map[string]any{"type": "array", "items": sub(), "maxItems": 2}
	}
	return g.object(sub)
}

func (g generator) object(sub func() any) map[string]any {
	s := map[string]any{"type": "object", "properties": map[string]any{"a": sub(), "b": sub()}, "additionalProperties": false}
	if g.IntN(2) == 0 {
		s["required"] = []any{"a"}
	}
	if g.IntN(4) == 0 {
		s["minProperties"] = 1
	}
	return s
}

func (g generator) value(depth int) any {
	if n := g.IntN(9); depth == 0 || n < 5 {
		return []any{0, 1, 2, "", "a", "aa", nil, true}[g.IntN(8)]
	} else if n < 6 {
		return []any{g.value(depth - 1)}
	}
	v := map[string]any{}
	for _, k := range []string{"a", "b", "a", "c"}[:g.IntN(4)] {
		v[k] = g.value(depth - 1)
	}
	return v
}

// What the published schema accepts has to be what the operation accepts, or
// models would be led astray.
func TestToolAgreesWithOperation(t *testing.T) {
	g := generator{rand.New(rand.NewPCG(1, 2))}
	marshal := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	seen := map[[2]bool]int{}
	for range 300 {
		var body map[string]any
		if g.IntN(3) == 0 {
			body = asObject(g.schema(2, "x", "y"))
		} else {
			body = g.object(func() any { return g.schema(2, "x", "y") })
		}
		body["$defs"] = map[string]any{"x": g.schema(2, "y"), "y": g.schema(1)}
		spec := published("POST", "/x", domain.RequestSchema{Query: raw(`{"type":"object","additionalProperties":false,"properties":{"q":{"type":"string"}}}`), Body: marshal(body)})
		o := op(t, spec)
		visible, err := schema.Compile(o.Tool().Input)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(o.Tool().Input), "$ref") {
			t.Fatalf("a reference is left in %s", o.Tool().Input)
		}
		for range 6 {
			args, ok := g.value(3).(map[string]any)
			if !ok {
				args = map[string]any{}
			}
			if !o.Tool().flat {
				args = map[string]any{"body": args}
				if g.IntN(8) == 0 {
					args = map[string]any{}
				}
			}
			enc := marshal(args)
			decoded, err := schema.Decode(enc)
			if err != nil {
				t.Fatal(err)
			}
			shown := visible.Validate("", decoded)
			p, actual := o.Tool().Params(enc)
			if actual == nil {
				_, actual = o.Prepare(p)
			}
			if (shown == nil) != (actual == nil) {
				t.Fatalf("arguments %s\nschema shown:  %v\nthe operation: %v\nbody: %s\ntool: %s", enc, shown, actual, spec.Request.Body, o.Tool().Input)
			}
			seen[[2]bool{o.Tool().flat, actual == nil}]++
		}
	}
	for _, flat := range []bool{true, false} {
		for _, valid := range []bool{true, false} {
			if n := seen[[2]bool{flat, valid}]; n < 40 {
				t.Errorf("flat %t, valid %t: only %d cases", flat, valid, n)
			}
		}
	}
}
