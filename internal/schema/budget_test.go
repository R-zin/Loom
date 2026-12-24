package schema

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/R-zin/Loom/internal/domain"
)

func nested(before, inner, after string, n int) string {
	return strings.Repeat(before, n) + inner + strings.Repeat(after, n)
}

// list repeats an item. A %d in it becomes the position.
func list(n int, item string) string {
	var b strings.Builder
	for i := range n {
		b.WriteByte(',')
		if strings.Contains(item, "%d") {
			fmt.Fprintf(&b, item, i)
		} else {
			b.WriteString(item)
		}
	}
	return b.String()[1:]
}

// tighten divides the budgets for evaluations by ten until the test ends, which
// then gets by with a tenth of the data.
func tighten(t *testing.T) {
	budget, limit := validateBudget, matchTime
	t.Cleanup(func() { validateBudget, matchTime = budget, limit })
	validateBudget, matchTime = budget/10, limit/10
}

// cheap fails the test if f takes more time or memory than it should. The
// limits are far above what the budgets allow, for the sake of slow machines,
// and far below what most cases would take without them.
func cheap(t *testing.T, f func()) {
	t.Helper()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	f()
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; took > 10*time.Second || mb > 400 {
		t.Errorf("took %s and %d MiB", took, mb)
	}
}

// Most of these stay within all limits but one.
func TestExpensiveSchemasAreRefused(t *testing.T) {
	var inside []string
	for i := range 300 {
		inside = append(inside, `{"$ref":"#/x`+strings.Repeat("/not", i)+`"}`)
	}
	for name, s := range map[string]string{
		"deep items":        nested(`{"items":`, `{}`, `}`, 5000),
		"deep properties":   nested(`{"properties":{"a":`, `{}`, `}}`, 2500),
		"deep allOf":        nested(`{"allOf":[`, `{}`, `]}`, 2500),
		"many nodes":        `{"anyOf":[` + list(12_000, `{}`) + `]}`,
		"many deep nodes":   nested(`{"if":`, `{"anyOf":[`+list(600, `true`)+`]}`, `}`, 1200),
		"large repetitions": `{"patternProperties":{` + list(60, `"(?:%d`+strings.Repeat("a", 3000)+`){1000}":{}`) + `}}`,
		"many repetitions":  `{"patternProperties":{` + list(8000, `"(?:p%d){1,900}":{}`) + `}}`,
		"large patterns":    `{"patternProperties":{` + list(40, `"^[\\pL\\pN%d]{1,100}$":{}`) + `}}`,
		"large classes":     `{"patternProperties":{` + list(2000, `"[\\pL\\pN]{%d}":{}`) + `}}`,
		"long names":        `{"properties":{"` + strings.Repeat("a", 100_000) + `":{"anyOf":[` + list(20_000, `{}`) + `]}}}`,
		// Little remains of these, but reading them takes long.
		"many tables":           `{"patternProperties":{` + list(3, `"[%d`+strings.Repeat(`\\pL`, 2600)+`]":{}`) + `}}`,
		"wide ranges":           `{"patternProperties":{` + list(3, `"(?i)[%d`+strings.Repeat(`a-\\x{1ffff}`, 200)+`]":{}`) + `}}`,
		"wide ranges, in short": `{"patternProperties":{` + list(3, `"(?s:(?mi:[%d`+strings.Repeat(`a-𞤀`, 200)+`]))":{}`) + `}}`,
		// Each of these makes the library copy its index of all nodes.
		"unusual references":         `{"allOf":[` + list(3000, `{}`) + `],"anyOf":[` + list(500, `{"$ref":"#/x/%d"}`) + `],"x":[` + list(500, `{}`) + `]}`,
		"unusual references, nested": `{"allOf":[` + strings.Join(inside, ",") + `],"x":` + nested(`{"not":`, `{}`, `}`, 300) + `}`,
		"$defs before they existed":  `{"$schema":"http://json-schema.org/draft-07/schema#","allOf":[` + list(3000, `{}`) + `],"anyOf":[` + list(500, `{"$ref":"#/$defs/%d"}`) + `],"$defs":{` + list(500, `"%d":{}`) + `}}`,
	} {
		t.Run(name, func(t *testing.T) {
			cheap(t, func() {
				if _, err := Compile(json.RawMessage(s)); !errors.Is(err, errTooComplex) {
					t.Errorf("%.200v", err)
				}
			})
		})
	}
}

func TestExpensiveValuesAreRefused(t *testing.T) {
	tighten(t)
	text := func(n int) string { return `"` + strings.Repeat("a", n) + `!"` }
	// Every visit at the end of a long chain looks back at the whole chain.
	chain := `{"$ref":"#/$defs/0","$defs":{"4030":{"type":"null"}`
	for i := range 4030 {
		if i < 4000 {
			chain += fmt.Sprintf(`,"%d":{"$ref":"#/$defs/%d"}`, i, i+1)
		} else {
			chain += fmt.Sprintf(`,"%d":{"allOf":[{"$ref":"#/$defs/%d"},{"$ref":"#/$defs/%d"}]}`, i, i+1, i+1)
		}
	}
	chain += `}}`
	for name, tc := range map[string]struct{ schema, value string }{
		// The library decides these three before it calls any of our code.
		"many of the wrong type":  {`{"items":{"type":"integer"}}`, `[` + list(300_000, `"a"`) + `]`},
		"many outside of an enum": {`{"items":{"enum":[` + list(900, `"%d"`) + `]}}`, `[` + list(20_000, `"x"`) + `]`},
		"many false schemas":      {`{"prefixItems":[true],"items":false}`, `[` + list(300_000, `1`) + `]`},

		"many in a small enum":  {`{"items":{"enum":[` + list(200, `%d`) + `]}}`, `[` + list(8_000, strings.Repeat("7", 390)) + `]`},
		"many long numbers":     {`{"items":{"type":"integer","multipleOf":1e-390}}`, `[` + list(50_000, `1e390`) + `]`},
		"many short lists":      {`{"items":{"uniqueItems":true}}`, `[` + list(30_000, `[0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19]`) + `]`},
		"long names":            {`{"allOf":[` + list(2000, `{"properties":{"a":{}}}`) + `]}`, `{` + text(2_000_000) + `:1}`},
		"tracking what is seen": {`{"unevaluatedProperties":false,"allOf":[` + list(100, `{"minProperties":1}`) + `]}`, `{` + list(5000, `"%d":1`) + `}`},
		"long text in a format": {`{"allOf":[` + list(4000, `{"format":"uri-template"}`) + `]}`, text(100_000)},

		"many required":            {`{"items":{"required":[` + list(20_000, `"p%d"`) + `]}}`, `[` + list(30_000, `{}`) + `]`},
		"many numbers in enum":     {`{"items":{"enum":[` + list(20_000, `%d`) + `]}}`, `[` + list(2_000, `-1`) + `]`},
		"long text, one node":      {`{"allOf":[` + list(5000, `{"maxLength":9}`) + `]}`, text(500_000)},
		"long lists of numbers":    {`{"allOf":[` + list(100, `{"uniqueItems":true}`) + `]}`, `[` + list(4000, `%d`) + `]`},
		"long lists of texts":      {`{"allOf":[` + list(100, `{"uniqueItems":true}`) + `]}`, `[` + list(4000, `"%d"`) + `]`},
		"long chain of references": {chain, `1`},
		"deep errors": {`{"properties":{"c":{"$ref":"#"}},"additionalProperties":false}`,
			nested(`{"x":1,"c":`, `{}`, `}`, 9000)},

		"slow pattern, long text":   {`{"pattern":"(?:a?){1000}$"}`, text(2_000_000)},
		"slow pattern, many texts":  {`{"items":{"pattern":"(?:a?){1000}$"}}`, `[` + list(20_000, text(30)) + `]`},
		"long text without anchor":  {`{"pattern":"[a-z]{1,1000}$"}`, text(2_000_000)},
		"pattern from the value":    {`{"format":"regex"}`, `"(?:` + strings.Repeat("a", 3000) + `){1000}"`},
		"patterns from the value":   {`{"items":{"format":"regex"}}`, `[` + list(5000, `"(?:a%d){1000}"`) + `]`},
		"many classes":              {`{"items":{"format":"regex"}}`, `[` + list(12, `"[%d`+strings.Repeat(`\\w`, 4000)+`]"`) + `]`},
		"wide ranges":               {`{"format":"regex"}`, `"(?i)[` + strings.Repeat(`a-\\x{1ffff}`, 200) + `]"`},
		"long pattern of the value": {`{"format":"regex"}`, `"` + strings.Repeat(`\\pL`, 1_000_000) + `"`},
	} {
		t.Run(name, func(t *testing.T) {
			v := compile(t, tc.schema)
			x, err := Decode([]byte(tc.value))
			if err != nil {
				t.Fatal(err)
			}
			cheap(t, func() {
				if err := v.Validate("body", x); err == nil || !strings.Contains(err.Error(), ErrTooComplex.Error()) {
					t.Errorf("%.200v", err)
				}
			})
		})
	}
}

// Every one of these errors would quote the whole name.
func TestLongErrorsAreCheap(t *testing.T) {
	tighten(t)
	v := compile(t, `{"allOf":[`+list(900, `{"additionalProperties":false}`)+`]}`)
	x, err := Decode([]byte(`{"` + strings.Repeat("a", 200_000) + `":1}`))
	if err != nil {
		t.Fatal(err)
	}
	cheap(t, func() {
		ve, ok := errors.AsType[*domain.ValidationError](v.Validate("body", x))
		if !ok || len(ve.Fields) != 1 || !strings.HasPrefix(ve.Fields[0].Message, "additional properties 'aaa") || len(ve.Fields[0].Message) > maxMessage+3 {
			t.Errorf("%.900v", ve)
		}
	})
}

func TestDecodeRefusesAbsurdNumbers(t *testing.T) {
	for _, s := range []string{
		"1e401", "1E+401", "-1.5e-401", "1e999999999999999999999", "1e-9223372036854775808", "1e9223372036854775807", strings.Repeat("9", 403), "0." + strings.Repeat("9", 401),
		`{"a":[1,{"b":1e1000001}]}`,
	} {
		if v, err := Decode([]byte(s)); err == nil {
			t.Errorf("%.40s: decoded to %.40v", s, v)
		}
	}
	for _, s := range []string{
		"0", "-0.0", "1.7976931348623157e308", "5e-324", "1E+399", strings.Repeat("9", 400), `"1e999999"`, `{"1e999999":[true,null]}`,
	} {
		if _, err := Decode([]byte(s)); err != nil {
			t.Errorf("%.40s: %v", s, err)
		}
	}
}

// What people really use must stay far away from the limits.
func TestOrdinarySchemasFitBudgets(t *testing.T) {
	tighten(t)
	matchTime = time.Minute // since the race detector makes patterns very slow
	column := `"c%d":{"type":["string","null"],"description":"A column of the table","minLength":1,"maxLength":255,"pattern":"^[^<>]{1,255}$"}`
	for name, tc := range map[string]struct{ schema, value string }{
		"wide object":           {`{"type":"object","properties":{` + list(1800, column) + `}}`, `{"c7":"x"}`},
		"every keyword small":   {`{"type":"object","properties":{` + list(6000, `"c%d":{"type":"string"}`) + `}}`, `{"c7":"x"}`},
		"names in any language": {`{"properties":{` + list(12, `"c%d":{"pattern":"^[\\p{L}\\p{M}\\p{N} .,'-]{1,1%[1]d}$"}`) + `}}`, `{"c7":"Ünal"}`},
		"patterns without case": {`{"properties":{` + list(40, `"c%d":{"pattern":"(?i)^[a-z0-9\\x{80}-\\x{10ffff}'-]+%[1]d$"}`) + `}}`, `{"c7":"ÉCOLE7"}`},
		"many small patterns":   {`{"properties":{` + list(1500, `"c%d":{"pattern":"^[A-Z]{2}%[1]d[a-z0-9-]{3,20}$"}`) + `}}`, `{"c7":"AB7abc"}`},
		"nested like a tree":    {nested(`{"type":"object","properties":{"a":`, `{"type":"string"}`, `}}`, 60), nested(`{"a":`, `"x"`, `}`, 60)},
		"large enum":            {`{"enum":[` + list(9000, `"Airport %d"`) + `]}`, `"Airport 8999"`},
		"rows with patterns":    {`{"items":{"properties":{` + list(8, column) + `}}}`, `[` + list(1000, `{`+strings.ReplaceAll(list(8, `"c%d":"Some ordinary text"`), "%", "")+`}`) + `]`},
		"rows with an enum":     {`{"items":{"enum":[` + list(250, `"C%d"`) + `]}}`, `[` + list(10_000, `"C249"`) + `]`},
		"rows with numbers":     {`{"items":{"type":"number","minimum":0,"maximum":1e9,"multipleOf":0.01}}`, `[` + list(10_000, `12.34`) + `]`},
		"rows with choices":     {`{"items":{"anyOf":[{"type":"integer"},{"type":"null"},{"type":"string"}]}}`, `[` + list(10_000, `"x"`) + `]`},
		"embedding":             {`{"type":"array","items":{"type":"number"},"minItems":1}`, `[` + list(30_000, `-0.012345678`) + `]`},
		"unique identifiers":    {`{"uniqueItems":true,"items":{"type":"integer"}}`, `[` + list(10_000, `%d`) + `]`},
		"file in base64":        {`{"pattern":"^[A-Za-z0-9+/]+={0,2}$","maxLength":40000000}`, `"` + strings.Repeat("a", 3_000_000) + `=="`},
		"long text and a limit": {`{"type":"string","minLength":1,"maxLength":40000000}`, `"` + strings.Repeat("é", 1_500_000) + `"`},
	} {
		t.Run(name, func(t *testing.T) {
			if err := check(t, compile(t, tc.schema), tc.value); err != nil {
				t.Errorf("%.300v", err)
			}
		})
	}
}

// However many requests come in at once, there is one copy per core at most.
func TestBurstSharesCopies(t *testing.T) {
	v := compile(t, `{"properties":{`+list(3000, `"c%d":{"type":"string"}`)+`}}`)
	if n := cap(v.ready); n > runtime.GOMAXPROCS(0) {
		t.Errorf("up to %d copies", n)
	}
	cheap(t, func() {
		var wg sync.WaitGroup
		for range 200 {
			wg.Go(func() {
				if err := v.Validate("body", map[string]any{"c7": "x"}); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	})
}

// The gates must not change what the library finds.
func TestGatesDoNotChangeVerdicts(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	g := generator{r}
	verdicts := map[bool]int{}
	for range 1000 {
		draft := []string{"https://json-schema.org/draft/2020-12/schema", "https://json-schema.org/draft/2019-09/schema", "http://json-schema.org/draft-07/schema#"}[r.IntN(3)]
		root := g.schema(3)
		root["$schema"], root["$defs"] = draft, map[string]any{"a": g.schema(2), "b": g.schema(1), "c": map[string]any{"type": "integer"}}
		src, err := json.Marshal(root)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := Decode(src)
		if err != nil {
			t.Fatal(err)
		}
		c := jsonschema.NewCompiler()
		c.AssertFormat()
		if err := c.AddResource(resource, doc); err != nil {
			t.Fatal(err)
		}
		plain, wantErr := c.Compile(resource)
		v, err := Compile(src)
		if err != nil && strings.HasSuffix(err.Error(), "would never end") {
			continue
		}
		if (err == nil) != (wantErr == nil) {
			t.Fatalf("schema %s: %v, want %v", src, err, wantErr)
		}
		if err != nil {
			continue // such as an enum with the same value twice
		}
		for range 10 {
			enc, err := json.Marshal(g.value(3))
			if err != nil {
				t.Fatal(err)
			}
			x, err := Decode(enc)
			if err != nil {
				t.Fatal(err)
			}
			var want, got []domain.FieldError
			if ve, ok := errors.AsType[*jsonschema.ValidationError](plain.Validate(x)); ok {
				want = flatten("body", ve)
			}
			if ve, ok := errors.AsType[*domain.ValidationError](v.Validate("body", x)); ok {
				got = ve.Fields
			}
			// Which errors are left out when there are too many is a matter of luck.
			if (got == nil) != (want == nil) || max(len(got), len(want)) < maxErrors && !maps.Equal(plainly(got), plainly(want)) {
				t.Fatalf("schema %s\nvalue  %s\ngot    %v\nwant   %v", src, enc, got, want)
			}
			if slices.ContainsFunc(want, func(f domain.FieldError) bool { return strings.Contains(f.Message, "cycle") }) {
				t.Fatalf("schema %s\nvalue  %s\nnever ends: %v", src, enc, want)
			}
			verdicts[want == nil]++
		}
	}
	if verdicts[true] < 1000 || verdicts[false] < 1000 {
		t.Errorf("one-sided: %v", verdicts)
	}
}

// plainly brings errors into a form in which it does not matter that the
// library lists properties in random order.
func plainly(errs []domain.FieldError) map[string]bool {
	out := map[string]bool{}
	for _, e := range errs {
		words := strings.FieldsFunc(e.Message, func(r rune) bool { return strings.ContainsRune(", '", r) })
		slices.Sort(words)
		out[e.Field+": "+strings.Join(words, " ")] = true
	}
	return out
}

func TestEndlessReferencesAreRefused(t *testing.T) {
	const d7 = `"$schema":"http://json-schema.org/draft-07/schema#",`
	for _, s := range []string{
		`{"$ref":"#"}`,
		`{"$ref":"#/$defs/a","$defs":{"a":{"$ref":"#/$defs/b"},"b":{"anyOf":[{"type":"null"},{"$ref":"#/$defs/a"}]}}}`,
		`{"properties":{"a":{"not":{"$ref":"#/properties/a"}}}}`,
		`{"items":{"if":true,"then":{"$ref":"#/items"}}}`,
		`{"dependentSchemas":{"a":{"allOf":[{"$ref":"#"}]}}}`,
		`{` + d7 + `"dependencies":{"a":{"oneOf":[{"$ref":"#"}]}}}`,
		`{` + d7 + `"if":{"type":"null"},"else":{"$ref":"#"}}`,
	} {
		if _, err := Compile(json.RawMessage(s)); err == nil || !strings.Contains(err.Error(), "would never end") {
			t.Errorf("%s: %v", s, err)
		}
	}
	for _, s := range []string{
		`{"properties":{"a":{"$ref":"#"}},"items":{"$ref":"#"}}`,
		`{"allOf":[{"$ref":"#/$defs/a"},{"$ref":"#/$defs/a"}],"$defs":{"a":{"additionalProperties":{"$ref":"#"}}}}`,
	} {
		if _, err := Compile(json.RawMessage(s)); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
}

// generator makes up schemas and values that have something to do with each
// other.
type generator struct{ *rand.Rand }

func (g generator) name() string { return string("abc"[g.IntN(3)]) }

func (g generator) value(depth int) any {
	n := 8
	if depth == 0 {
		n = 6
	}
	switch g.IntN(n) {
	case 0:
		return nil
	case 1:
		return g.IntN(2) == 0
	case 2, 3:
		return []any{0, 1, 2, 5, 1.5, -3}[g.IntN(6)]
	case 4, 5:
		return []string{"", "a", "b", "abc", "2026-01-02", "a@b.test"}[g.IntN(6)]
	case 6:
		var list []any
		for range g.IntN(4) {
			list = append(list, g.value(depth-1))
		}
		return append([]any{}, list...)
	default:
		obj := map[string]any{}
		for range g.IntN(4) {
			obj[g.name()] = g.value(depth - 1)
		}
		return obj
	}
}

func (g generator) schema(depth int) map[string]any {
	s := map[string]any{}
	sub := func() any {
		switch g.IntN(12) {
		case 0:
			return true
		case 1:
			return false
		}
		return g.schema(depth - 1)
	}
	subs := func() []any { return []any{sub(), sub(), sub()}[:1+g.IntN(3)] }
	flat := []func(){
		func() {
			s["type"] = []any{"object", "array", "string", "integer", "number", "null", "boolean"}[g.IntN(7)]
		},
		func() { s["type"] = []any{"object", "array", "integer"} },
		func() { s["const"] = g.value(1) },
		func() { s["enum"] = []any{g.value(1), g.value(1), 1, "a"} },
		func() { s["minimum"], s["exclusiveMaximum"] = g.IntN(3), 5 },
		func() { s["multipleOf"] = 0.5 },
		func() { s["minLength"], s["maxLength"] = 1, 5 },
		func() { s["pattern"] = []string{"^a", "b$", "^[a-z]+$"}[g.IntN(3)] },
		func() { s["format"] = []string{"date", "email", "regex"}[g.IntN(3)] },
		func() { s["required"] = []any{g.name()} },
		func() { s["minProperties"], s["maxItems"], s["uniqueItems"] = 1, 2, true },
	}
	deep := []func(){
		func() { s["properties"] = map[string]any{g.name(): sub(), g.name(): sub()} },
		func() { s["patternProperties"] = map[string]any{"^[ab]": sub()} },
		func() { s["additionalProperties"] = sub() },
		func() { s["propertyNames"] = sub() },
		func() { s["items"] = sub() },
		func() { s["contains"], s["minContains"], s["maxContains"] = sub(), g.IntN(2), 2 },
		func() { s["allOf"] = subs() },
		func() { s["anyOf"] = subs() },
		func() { s["oneOf"] = subs() },
		func() { s["not"] = sub() },
		func() { s["if"], s["then"], s["else"] = sub(), sub(), sub() },
		func() { s["dependentSchemas"] = map[string]any{g.name(): sub()} },
		func() { s["dependentRequired"] = map[string]any{g.name(): []any{g.name()}} },
		func() { s["dependencies"] = map[string]any{"a": sub(), "b": []any{"c"}} },
		func() { s["unevaluatedProperties"] = sub() },
		func() { s["unevaluatedItems"] = sub() },
		func() { s["$ref"] = "#/$defs/" + g.name() },
		func() { s["properties"] = map[string]any{"a": map[string]any{"$ref": "#"}} },
	}
	for range 1 + g.IntN(2) {
		flat[g.IntN(len(flat))]()
	}
	if depth > 0 {
		for range 1 + g.IntN(3) {
			deep[g.IntN(len(deep))]()
		}
	}
	return s
}
