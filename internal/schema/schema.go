// Package schema compiles and evaluates JSON Schemas that may come from
// untrusted clients. Drafts 4 to 2020-12 are supported.
//
// Three things make that safe: references never leave the document, patterns
// use RE2 (linear time), and every evaluation runs on a work budget, because a
// few nested references can otherwise demand exponential time.
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/R-zin/Loom/internal/domain"
)

const (
	maxSchemaBytes = 256 << 10
	maxVisits      = 500_000 // schema nodes evaluated per call to Validate
	maxErrors      = 20
	maxMessage     = 300

	// resource is the base URI of every schema; relative references resolve
	// against it and are then refused by noLoader.
	resource = "https://loom.invalid/schema"
)

var printer = message.NewPrinter(language.English)

// ErrTooComplex is returned when an evaluation exceeds its work budget.
var ErrTooComplex = errors.New("schema is too expensive to evaluate for this value")

// Validator is a compiled schema. It is safe for concurrent use.
type Validator struct {
	doc  any
	pool sync.Pool // of *instance
}

// instance pairs a compiled schema with the budget its nodes draw from, so it
// serves one evaluation at a time.
type instance struct {
	schema *jsonschema.Schema
	left   int
}

type exhausted struct{}

func (in *instance) tick() {
	if in.left--; in.left < 0 {
		panic(exhausted{})
	}
}

// noLoader refuses every external reference.
type noLoader struct{}

func (noLoader) Load(string) (any, error) {
	return nil, errors.New("external references are not allowed; use $defs")
}

// Compile parses and checks a schema.
func Compile(raw json.RawMessage) (*Validator, error) {
	if len(raw) > maxSchemaBytes {
		return nil, fmt.Errorf("schema is larger than %d bytes", maxSchemaBytes)
	}
	doc, err := Decode(raw)
	if err != nil {
		return nil, err
	}
	v := &Validator{doc: doc}
	in, err := v.compile()
	if err != nil {
		return nil, err
	}
	v.pool.Put(in)
	return v, nil
}

func (v *Validator) compile() (*instance, error) {
	c := jsonschema.NewCompiler()
	c.UseLoader(noLoader{})
	c.AssertFormat()
	if err := c.AddResource(resource, v.doc); err != nil {
		return nil, describe(err)
	}
	s, err := c.Compile(resource)
	if err != nil {
		return nil, describe(err)
	}
	in := &instance{schema: s}
	if err := in.meter(reflect.ValueOf(s), map[*jsonschema.Schema]bool{}); err != nil {
		return nil, err
	}
	return in, nil
}

func describe(err error) error {
	if se, ok := errors.AsType[*jsonschema.SchemaValidationError](err); ok {
		if ve, ok := errors.AsType[*jsonschema.ValidationError](se.Err); ok {
			f := flatten("schema", ve)[0]
			return fmt.Errorf("%s: %s", f.Field, f.Message)
		}
	}
	return errors.New(clip(strings.ReplaceAll(err.Error(), resource, "")))
}

var schemaType = reflect.TypeFor[jsonschema.Schema]()

// meter makes every reachable schema node draw from the budget. It piggybacks
// on the format check, which runs before a node descends into any other node.
// Walking by reflection picks up every keyword that can hold a subschema.
func (in *instance) meter(v reflect.Value, seen map[*jsonschema.Schema]bool) error {
	switch v.Kind() {
	case reflect.Interface:
		return in.meter(v.Elem(), seen)
	case reflect.Slice:
		for i := range v.Len() {
			if err := in.meter(v.Index(i), seen); err != nil {
				return err
			}
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			if err := in.meter(it.Value(), seen); err != nil {
				return err
			}
		}
	case reflect.Pointer:
		if v.IsNil() || v.Type().Elem() != schemaType {
			return nil
		}
		s := v.Interface().(*jsonschema.Schema)
		if seen[s] {
			return nil
		}
		seen[s] = true
		if s.DynamicRef != nil || s.RecursiveRef != nil {
			// Their targets are only known during evaluation, out of our reach.
			return errors.New("$dynamicRef and $recursiveRef are not supported")
		}
		for i := range schemaType.NumField() {
			if schemaType.Field(i).IsExported() {
				if err := in.meter(v.Elem().Field(i), seen); err != nil {
					return err
				}
			}
		}
		inner := s.Format
		name, check := "", func(any) error { return nil }
		if inner != nil {
			name, check = inner.Name, inner.Validate
		}
		s.Format = &jsonschema.Format{Name: name, Validate: func(x any) error {
			in.tick()
			return check(x)
		}}
	}
	return nil
}

// Validate checks a value produced by Decode. Problems are reported as a
// domain.ValidationError whose fields start with prefix.
func (v *Validator) Validate(prefix string, value any) (err error) {
	in, _ := v.pool.Get().(*instance)
	if in == nil {
		if in, err = v.compile(); err != nil {
			return err
		}
	}
	defer v.pool.Put(in)
	in.left = maxVisits
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(exhausted); !ok {
				panic(r)
			}
			err = domain.Invalid(prefix, "%s", ErrTooComplex)
		}
	}()
	err = in.schema.Validate(value)
	if ve, ok := errors.AsType[*jsonschema.ValidationError](err); ok {
		return &domain.ValidationError{Fields: flatten(prefix, ve)}
	}
	return err
}

// flatten turns the library's error tree into its leaves, ordered by location.
func flatten(prefix string, root *jsonschema.ValidationError) []domain.FieldError {
	found := map[domain.FieldError]bool{}
	var walk func(*jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(found) >= maxErrors {
			return
		}
		if len(e.Causes) == 0 {
			var loc strings.Builder
			loc.WriteString(prefix)
			for _, tok := range e.InstanceLocation {
				loc.WriteByte('/')
				loc.WriteString(pointerEscaper.Replace(tok))
			}
			found[domain.FieldError{Field: clip(loc.String()), Message: clip(e.ErrorKind.LocalizedString(printer))}] = true
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(root)
	return slices.SortedFunc(maps.Keys(found), func(a, b domain.FieldError) int {
		return strings.Compare(a.Field+"\x00"+a.Message, b.Field+"\x00"+b.Message)
	})
}

var pointerEscaper = strings.NewReplacer("~", "~0", "/", "~1")

func clip(s string) string {
	if len(s) <= maxMessage {
		return s
	}
	return strings.ToValidUTF8(s[:maxMessage], "") + "…"
}

// Decode parses exactly one JSON document, keeping numbers as json.Number.
func Decode(raw []byte) (any, error) {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("is not valid JSON")
	}
	return v, nil
}
