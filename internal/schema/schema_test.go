package schema

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/R-zin/Loom/internal/domain"
)

func compile(t *testing.T, s string) *Validator {
	t.Helper()
	v, err := Compile(json.RawMessage(s))
	if err != nil {
		t.Fatalf("compile %s: %v", s, err)
	}
	t.Cleanup(func() {
		// Copies may still be in the making, on budgets that the next test changes.
		for range cap(v.ready) - len(v.spare) {
			<-v.ready
		}
	})
	return v
}

func check(t *testing.T, v *Validator, doc string) error {
	t.Helper()
	x, err := Decode([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return v.Validate("body", x)
}

func TestValidate(t *testing.T) {
	v := compile(t, `{
		"type":"object","required":["model","n"],"additionalProperties":false,
		"properties":{
			"model":{"type":"string","pattern":"^[a-z0-9-]+$"},
			"n":{"type":"integer","minimum":1,"maximum":10},
			"to":{"type":"array","items":{"type":"string","format":"email"}}}}`)
	if err := check(t, v, `{"model":"m-1","n":3,"to":["a@b.test"]}`); err != nil {
		t.Fatal(err)
	}
	for doc, field := range map[string]string{
		`{"model":"m"}`:                      "body",
		`{"model":"NO","n":1}`:               "body/model",
		`{"model":"m","n":11}`:               "body/n",
		`{"model":"m","n":1.5}`:              "body/n",
		`{"model":"m","n":1,"to":["a","b"]}`: "body/to/0",
		`{"model":"m","n":1,"x":1}`:          "body",
		`[]`:                                 "body",
	} {
		ve, ok := errors.AsType[*domain.ValidationError](check(t, v, doc))
		if !ok || ve.Fields[0].Field != field || ve.Fields[0].Message == "" {
			t.Errorf("%s: got %+v, want field %s", doc, ve, field)
		}
	}
}

func TestDraftsAndLocalRefs(t *testing.T) {
	for _, draft := range []string{
		"http://json-schema.org/draft-04/schema#", "http://json-schema.org/draft-07/schema#",
		"https://json-schema.org/draft/2019-09/schema", "https://json-schema.org/draft/2020-12/schema",
	} {
		v := compile(t, `{"$schema":"`+draft+`","definitions":{"id":{"type":"integer"}},"properties":{"id":{"$ref":"#/definitions/id"}}}`)
		if check(t, v, `{"id":1}`) != nil || check(t, v, `{"id":"x"}`) == nil {
			t.Errorf("%s: wrong verdict", draft)
		}
	}
}

func TestCompileRejects(t *testing.T) {
	file := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(file, []byte(`{"type":"string"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]string{
		"not JSON":         `{`,
		"two documents":    `{} {}`,
		"wrong type value": `{"type":"strnig"}`,
		"bad pattern":      `{"pattern":"("}`,
		"negative length":  `{"minLength":-1}`,
		"dangling ref":     `{"$ref":"#/$defs/none"}`,
		"file ref":         `{"$ref":"file://` + file + `"}`,
		"metadata ref":     `{"$ref":"http://169.254.169.254/latest/meta-data"}`,
		"relative ref":     `{"$ref":"other.json"}`,
		"unknown draft":    `{"$schema":"https://evil.test/schema"}`,
		"dynamic ref":      `{"$dynamicRef":"#x","$defs":{"x":{"$dynamicAnchor":"x"}}}`,
		"too large":        `{"description":"` + strings.Repeat("a", MaxBytes) + `"}`,
		"huge number":      `{"maximum":1e999999999}`,
		"long pattern":     `{"pattern":"` + strings.Repeat("a", maxPattern+1) + `"}`,
	} {
		if _, err := Compile(json.RawMessage(s)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Without a budget each of these runs for years.
func TestExponentialSchemasAreStopped(t *testing.T) {
	tighten(t)
	deep := strings.Repeat(`{"x":`, 60) + `1` + strings.Repeat(`}`, 60)
	twice := func(op, ref string) string { return `"` + op + `":[{"$ref":"` + ref + `"},{"$ref":"` + ref + `"}]` }
	var chain strings.Builder
	for i := range 60 {
		fmt.Fprintf(&chain, `"d%d":{%s},`, i, twice("allOf", fmt.Sprintf("#/$defs/d%d", i+1)))
	}
	d7 := `"$schema":"http://json-schema.org/draft-07/schema#",`
	for name, s := range map[string]string{
		"recursive allOf":   `{"properties":{"x":{` + twice("allOf", "#") + `}}}`,
		"recursive anyOf":   `{"properties":{"x":{` + twice("anyOf", "#") + `}},"required":["y"]}`,
		"recursive draft 7": `{` + d7 + `"properties":{"x":{` + twice("allOf", "#") + `}}}`,
		"doubling chain":    `{"$defs":{` + chain.String() + `"d60":{"type":"null"}},"$ref":"#/$defs/d0"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			v, err := Compile(json.RawMessage(s))
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			err = check(t, v, deep)
			if err == nil || !strings.Contains(err.Error(), ErrTooComplex.Error()) {
				t.Fatalf("err = %v", err)
			}
			if d := time.Since(start); d > 30*time.Second {
				t.Fatalf("gave up only after %s", d)
			}
			// The budget is per call, so a harmless value still passes or fails normally.
			if err := check(t, v, `1`); err != nil && strings.Contains(err.Error(), ErrTooComplex.Error()) && name != "doubling chain" {
				t.Fatalf("budget was not reset: %v", err)
			}
		})
	}
}

func TestLargeOrdinaryDocumentFitsBudget(t *testing.T) {
	v := compile(t, `{"items":{"type":"object","properties":{"a":{"type":"integer"},"b":{"type":"string"}}}}`)
	if err := check(t, v, `[`+strings.Repeat(`{"a":1,"b":"x"},`, 100_000)+`{"a":1}]`); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentUse(t *testing.T) {
	v := compile(t, `{"$ref":"http://json-schema.org/draft-07/schema#"}`)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 20 {
				if v.Validate("s", map[string]any{"type": "object"}) != nil || v.Validate("s", map[string]any{"type": "nope"}) == nil {
					t.Error("wrong verdict under concurrency")
				}
			}
		})
	}
	wg.Wait()
}

func TestPointer(t *testing.T) {
	doc, err := Decode([]byte(`{"a/b":{"~":[10,20]},"data":[{"id":1},{"x":2},{"id":3}],"*":"star"}`))
	if err != nil {
		t.Fatal(err)
	}
	n := func(s string) json.Number { return json.Number(s) }
	for p, want := range map[string]any{
		"/a~1b/~0/1": n("20"), "/data/0/id": n("1"), "/data/*/id": []any{n("1"), n("3")}, "/*": "star", "": doc,
	} {
		ptr, err := ParsePointer(p)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := ptr.Lookup(doc); !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%q = %v, %v", p, got, ok)
		}
	}
	for _, p := range []string{"/nope", "/data/9", "/data/01", "/data/-1", "/*/x"} {
		ptr, _ := ParsePointer(p)
		if v, ok := ptr.Lookup(doc); ok {
			t.Errorf("%q unexpectedly found %v", p, v)
		}
	}
	for _, p := range []string{"a", "/~2", "/a~"} {
		if _, err := ParsePointer(p); err == nil {
			t.Errorf("accepted %q", p)
		}
	}
}
