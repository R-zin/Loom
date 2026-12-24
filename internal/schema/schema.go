// Package schema compiles and evaluates JSON Schemas that may come from
// untrusted clients. Drafts 4 to 2020-12 are supported.
//
// Two things make that safe: references never leave the document, and both
// compiling and evaluating run on a budget. Without one, a few references to
// references take exponential time, and there are many less obvious ways to
// keep a server busy with a small schema or a small value.
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/R-zin/Loom/internal/domain"
)

// MaxBytes is the size of the largest schema that Compile accepts.
const MaxBytes = 256 << 10

const (
	maxErrors  = 20
	maxMessage = 300
	maxText    = 4 << 20 // of all messages looked at to find that many different ones

	// resource is the base URI of every schema; relative references resolve
	// against it and are then refused by noLoader.
	resource = "https://loom.invalid/schema"
)

var printer = message.NewPrinter(language.English)

// Validator is a compiled schema. It is safe for concurrent use.
type Validator struct {
	doc   any
	size  int
	ready chan *instance // compiled and not in use
	spare chan struct{}  // one for each instance that may be added
}

// noLoader refuses every external reference.
type noLoader struct{}

func (noLoader) Load(string) (any, error) {
	return nil, errors.New("external references are not allowed; use $defs")
}

// Compile parses and checks a schema.
func Compile(raw json.RawMessage) (*Validator, error) {
	if len(raw) > MaxBytes {
		return nil, fmt.Errorf("schema is larger than %d bytes", MaxBytes)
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
	v.size = in.size + len(raw)*docFactor
	// More instances than cores would only take up memory.
	n := max(1, min(runtime.GOMAXPROCS(0), maxSize/v.size))
	v.ready, v.spare = make(chan *instance, n), make(chan struct{}, n)
	v.ready <- in
	for range n - 1 {
		v.spare <- struct{}{}
	}
	return v, nil
}

// Size estimates how much memory the compiled schema takes up, which can be
// hundreds of times the size of its source. Heavy use multiplies it by the
// number of cores at most.
func (v *Validator) Size() int { return v.size }

// take waits for an instance that is not in use. Compiling another one takes
// much longer than most evaluations, so that happens in the background.
func (v *Validator) take() *instance {
	select {
	case in := <-v.ready:
		return in
	default:
	}
	select {
	case <-v.spare:
		go func() {
			if in, err := v.compile(); err == nil { // as it was the first time
				v.ready <- in
			}
		}()
	default:
	}
	return <-v.ready
}

func (v *Validator) compile() (in *instance, err error) {
	in = &instance{patterns: map[string]*pattern{}}
	defer func() { in.patterns = nil }()
	if !in.within(compileBudget, func() { err = in.compile(v.doc) }) {
		err = errTooComplex
	}
	return in, err
}

func (in *instance) compile(doc any) error {
	in.payToCompile(doc)
	c := jsonschema.NewCompiler()
	c.UseLoader(noLoader{})
	c.UseRegexpEngine(in.pattern)
	c.AssertFormat()
	if err := c.AddResource(resource, doc); err != nil {
		return describe(err)
	}
	s, err := c.Compile(resource)
	if err != nil {
		return describe(err)
	}
	in.schema = s
	return in.install()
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

// Validate checks a value produced by Decode. Problems are reported as a
// domain.ValidationError whose fields start with prefix.
func (v *Validator) Validate(prefix string, value any) (err error) {
	in := v.take()
	defer func() { v.ready <- in }()
	if !in.within(validateBudget, func() { err = in.schema.Validate(value) }) {
		return domain.Invalid(prefix, "%s", ErrTooComplex)
	}
	if ve, ok := errors.AsType[*jsonschema.ValidationError](err); ok {
		return &domain.ValidationError{Fields: flatten(prefix, ve)}
	}
	return err
}

// flatten turns the library's error tree into its leaves, ordered by location.
func flatten(prefix string, root *jsonschema.ValidationError) []domain.FieldError {
	found, left := map[domain.FieldError]bool{}, maxText
	var walk func(*jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(found) >= maxErrors || left < 0 {
			return
		}
		if len(e.Causes) == 0 {
			var loc strings.Builder
			loc.WriteString(prefix)
			for _, tok := range e.InstanceLocation {
				loc.WriteByte('/')
				loc.WriteString(pointerEscaper.Replace(tok))
			}
			message := e.ErrorKind.LocalizedString(printer)
			left -= 100 + loc.Len() + len(message)
			found[domain.FieldError{Field: clip(loc.String()), Message: clip(message)}] = true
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
	if !reasonable(v) {
		return nil, errors.New("has a number that is too long or out of range")
	}
	return v, nil
}
