package schema

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// All work is paid for before it is done, in units of about a nanosecond.
var (
	compileBudget  = 600_000_000
	validateBudget = 500_000_000

	// matchTime is for all patterns together, per evaluation. What a match costs
	// depends on the pattern and the text in ways that are hard to foresee. RE2
	// never backtracks, but [a-z]{1,1000}$ still takes a thousand steps for
	// each letter.
	matchTime = 2 * time.Second
)

// The prices are measured. None is exact, but none is off by orders of
// magnitude, so whatever a schema or a value looks like, it costs a second or
// two at worst.
const (
	// Compiling: what each value inside of a schema costs, and what is added if
	// it is an object or a boolean, since that can be a schema of its own.
	valuePrice = 3_000
	pairPrice  = 15  // for each node before it; the library searches a list of them
	levelPrice = 5   // for each level above it, squared
	pathPrice  = 30  // for each byte of the path to it
	copyPrice  = 250 // for each node, whenever their index is copied
	storePrice = 5   // for each byte that a compiled pattern takes up

	// Reading a pattern, which happens twice. What comes of it says little about
	// that: [\pL\pL\pL] is one table in the end.
	charPrice  = 1_000   // for each byte
	tablePrice = 300_000 // for each table of characters that it names, such as \pL
	foldPrice  = 50      // for each character in a range that ignores case

	// Validating: one node looks at one value.
	visitPrice   = 800
	depthPrice   = 20  // for each visit around this one
	memberPrice  = 50  // for each member of an object, item of a list, or name in the schema
	trackedPrice = 500 // instead, if the schema wants to know what has been evaluated
	bytePrice    = 2   // for each byte of a string, which gets copied
	formatPrice  = 30  // instead, if the node has a format
	digitPrice   = 20  // for each digit of a number
	numberPrice  = 600 // comparing or hashing a number
	hashPrice    = 200 // hashing anything else
	equalPrice   = 5   // comparing anything else, or one digit

	// What things take up once they are compiled, in bytes. In a pattern such as
	// \pL{1,100}, the table of characters is there a hundred times.
	nodeSize, instrSize, runeSize, docFactor = 2500, 200, 13, 4
)

const (
	maxSize    = 32 << 20 // of a compiled schema, in memory
	maxPattern = 8 << 10
	maxDigits  = 400 // of a number written out in full; a float64 needs up to 342
)

var (
	// ErrTooComplex is returned when an evaluation exceeds its budget.
	ErrTooComplex = errors.New("schema is too expensive to evaluate for this value")

	errTooComplex = errors.New("schema is too complex: it has too many parts, nests them too deeply, or has patterns that are too large")
)

// instance is a compiled schema with the budget its nodes draw from, so it
// serves one evaluation at a time.
type instance struct {
	schema   *jsonschema.Schema
	size     int                 // in memory, estimated
	left     int                 // of the budget
	matching time.Duration       // left for patterns
	depth    int                 // visits that have begun and not ended
	patterns map[string]*pattern // while compiling
}

type exhausted struct{}

func (in *instance) pay(price int) {
	if in.left -= price; in.left < 0 {
		panic(exhausted{})
	}
}

func (in *instance) store(bytes int) {
	if in.size += bytes; in.size > maxSize {
		panic(exhausted{})
	}
}

// within calls f with a fresh budget and reports whether that was enough.
func (in *instance) within(budget int, f func()) (ok bool) {
	in.left, in.matching, in.depth = budget, matchTime, 0
	defer func() {
		if r := recover(); r != nil {
			if _, spent := r.(exhausted); !spent {
				panic(r)
			}
			ok = false
		}
	}()
	f()
	return true
}

// payToCompile pays for all that the library does with a document which claims
// to be a schema.
func (in *instance) payToCompile(doc any) {
	var nodes int
	var oldDraft, innerIDs bool
	refs := map[string]bool{}
	var walk func(v any, depth, path int)
	walk = func(v any, depth, path int) {
		in.pay(valuePrice)
		switch v := v.(type) {
		case map[string]any:
			for name, x := range v {
				s, _ := x.(string)
				switch name {
				case "$ref", "$dynamicRef", "$recursiveRef":
					refs[s] = true
				case "$schema":
					oldDraft = oldDraft || strings.Contains(s, "draft-0")
				case "$id", "id":
					innerIDs = innerIDs || depth > 0
				}
				walk(x, depth+1, path+len("/")+len(name))
			}
		case []any:
			for _, x := range v {
				walk(x, depth+1, path+len("/99999"))
			}
			return
		case bool:
		default:
			return
		}
		nodes++
		in.store(nodeSize + 3*path)
		in.pay(nodes*pairPrice + depth*depth*levelPrice + path*pathPrice)
	}
	walk(doc, 0, 0)

	// A reference to a place where the library expects no schema makes it copy
	// its index and check that place on its own.
	for ref := range refs {
		_, fragment, _ := strings.Cut(ref, "#")
		fragment, err := url.PathUnescape(fragment)
		if err != nil || !strings.HasPrefix(fragment, "/") {
			continue // the whole document, an anchor, or refused in a moment
		}
		target := doc // which stands for not knowing better
		if p, err := ParsePointer(fragment); err == nil {
			if len(p) == 2 && (p[0] == "definitions" || p[0] == "$defs" && !oldDraft) {
				continue
			}
			if v, ok := p.Lookup(doc); ok && !innerIDs {
				target = v
			}
		}
		in.pay(nodes * copyPrice)
		walk(target, 0, 0)
	}
}

// install puts a gate in front of every node.
func (in *instance) install() error {
	seen := map[*jsonschema.Schema]bool{}
	collect(reflect.ValueOf(in.schema), seen)
	nodes := slices.SortedFunc(maps.Keys(seen), func(a, b *jsonschema.Schema) int { return cmp.Compare(a.Location, b.Location) })
	perMember, state := memberPrice, map[*jsonschema.Schema]int{}
	for _, s := range nodes {
		if s.DynamicRef != nil || s.RecursiveRef != nil {
			// Their targets are only known during evaluation, out of our reach.
			return errors.New("$dynamicRef and $recursiveRef are not supported")
		}
		if endless(s, state) {
			return fmt.Errorf("%s refers back to itself, so checking a value would never end", strings.TrimPrefix(s.Location, resource))
		}
		if s.UnevaluatedItems != nil || s.UnevaluatedProperties != nil {
			perMember = trackedPrice
		}
	}
	for _, s := range nodes {
		g := &gate{in: in, node: *s, price: visitPrice + upkeep(s), perMember: perMember, perByte: bytePrice, perDigit: digitPrice}
		if s.Format != nil {
			g.perByte = formatPrice
		}
		if s.Enum != nil {
			g.perDigit += len(s.Enum.Values) * equalPrice
		}
		for i := range schemaType.NumField() {
			if schemaType.Field(i).IsExported() {
				reflect.ValueOf(s).Elem().Field(i).SetZero()
			}
		}
		s.Extensions = []jsonschema.SchemaExt{g}
	}
	return nil
}

var schemaType = reflect.TypeFor[jsonschema.Schema]()

// collect finds all nodes within v. Walking by reflection picks up every
// keyword that can hold a schema.
func collect(v reflect.Value, seen map[*jsonschema.Schema]bool) {
	switch v.Kind() {
	case reflect.Interface:
		collect(v.Elem(), seen)
	case reflect.Slice:
		for i := range v.Len() {
			collect(v.Index(i), seen)
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			collect(it.Value(), seen)
		}
	case reflect.Pointer:
		if v.IsNil() || v.Type().Elem() != schemaType {
			return
		}
		s := v.Interface().(*jsonschema.Schema)
		if seen[s] {
			return
		}
		seen[s] = true
		for i := range schemaType.NumField() {
			if schemaType.Field(i).IsExported() {
				collect(v.Elem().Field(i), seen)
			}
		}
	}
}

// endless reports whether a node can come back to itself while it looks at one
// and the same value.
func endless(s *jsonschema.Schema, state map[*jsonschema.Schema]int) bool {
	const open, done = 1, 2
	if s == nil || state[s] == done {
		return false
	}
	if state[s] == open {
		return true
	}
	state[s] = open
	next := slices.Concat([]*jsonschema.Schema{s.Ref, s.Not, s.If, s.Then, s.Else}, s.AllOf, s.AnyOf, s.OneOf, slices.Collect(maps.Values(s.DependentSchemas)))
	for _, d := range s.Dependencies {
		if d, ok := d.(*jsonschema.Schema); ok {
			next = append(next, d)
		}
	}
	for _, n := range next {
		if endless(n, state) {
			return true
		}
	}
	state[s] = done
	return false
}

// upkeep prices the lists that a node goes through on every visit.
func upkeep(s *jsonschema.Schema) int {
	names := len(s.Required) + len(s.PatternProperties) + len(s.Dependencies) + len(s.DependentRequired) + len(s.DependentSchemas)
	for _, required := range s.DependentRequired {
		names += len(required)
	}
	for _, d := range s.Dependencies {
		required, _ := d.([]string)
		names += len(required)
	}
	price := names * memberPrice
	if s.Const != nil {
		price += weigh(*s.Const, equalPrice)
	}
	if s.Enum != nil {
		price += weigh(s.Enum.Values, equalPrice)
	}
	return price
}

// weigh prices going through v and everything inside of it.
func weigh(v any, price int) int {
	total := price
	switch v := v.(type) {
	case json.Number:
		total = numberPrice
	case string:
		total += len(v) / 4
	case map[string]any:
		for name, x := range v {
			total += len(name)/4 + weigh(x, price)
		}
	case []any:
		for _, x := range v {
			total += weigh(x, price)
		}
	}
	return total
}

// gate stands in front of a node and makes every visit pay. It has to be a
// node of its own, because the library decides on type, const and enum before
// it calls anything of ours.
type gate struct {
	in   *instance
	node jsonschema.Schema

	price, perMember, perByte, perDigit int
}

func (g *gate) Validate(ctx *jsonschema.ValidatorContext, x any) {
	price := g.price + g.in.depth*depthPrice
	switch x := x.(type) {
	case map[string]any:
		for name := range x {
			price += g.perMember + len(name)/4
		}
	case []any:
		price += len(x) * g.perMember
		if g.node.UniqueItems {
			if len(x) > 20 {
				price += weigh(x, hashPrice)
			} else { // each is compared with all others
				price += weigh(x, equalPrice) * len(x) / 2
			}
		}
	case string:
		price += len(x) * g.perByte
	case json.Number:
		price += digits(x) * g.perDigit
	}
	g.in.pay(price)
	g.in.depth++
	ctx.AddErr(ctx.Validate(&g.node, x, nil))
	g.in.depth--
}

// digits counts the digits of a number, written out in full. That is what
// computing with it depends on, and 1e999999 has a million.
func digits(n json.Number) int {
	mantissa, exponent := string(n), 0
	if i := strings.IndexAny(mantissa, "eE"); i >= 0 {
		var err error
		exponent, err = strconv.Atoi(mantissa[i+1:])
		if err != nil || exponent < -maxDigits || exponent > maxDigits {
			exponent = maxDigits + 1
		}
		mantissa = mantissa[:i]
	}
	return len(mantissa) + max(exponent, -exponent)
}

// reasonable reports whether all numbers in v can be computed with.
func reasonable(v any) bool {
	switch v := v.(type) {
	case json.Number:
		return digits(v) <= maxDigits
	case map[string]any:
		for _, x := range v {
			if !reasonable(x) {
				return false
			}
		}
	case []any:
		return !slices.ContainsFunc(v, func(x any) bool { return !reasonable(x) })
	}
	return true
}

// quickMatch is the largest product of instructions and bytes that is matched
// without looking at the clock: a tenth of a second at worst.
const quickMatch = 20_000_000

// pattern is a regular expression that keeps to matchTime.
type pattern struct {
	*regexp.Regexp
	in   *instance
	size int // in memory, estimated
}

// pattern compiles a regular expression. Under "format": "regex", it comes
// from the value that is being checked.
func (in *instance) pattern(s string) (jsonschema.Regexp, error) {
	if p := in.patterns[s]; p != nil {
		return p, nil
	}
	if len(s) > maxPattern {
		return nil, errors.New("is too long for a pattern")
	}
	in.payToParse(s)
	tree, err := syntax.Parse(s, syntax.Perl)
	if err != nil {
		return nil, err
	}
	p := &pattern{in: in, size: sizeOf(tree)}
	in.pay(p.size * storePrice)
	if in.patterns != nil {
		in.store(p.size)
		in.patterns[s] = p
	}
	p.Regexp, err = regexp.Compile(s)
	return p, err
}

var ignoresCase = regexp.MustCompile(`\(\?[imsU]*i`)

// lastCased is the last character that comes in upper and lower case.
const lastCased = 0x1e943

func (in *instance) payToParse(s string) {
	in.pay(len(s)*charPrice + (strings.Count(s, `\p`)+strings.Count(s, `\P`))*tablePrice)
	if !ignoresCase.MatchString(s) {
		return
	}
	// A range such as a-\x{10ffff} is gone through character by character. This
	// takes all ranges to begin with the first one there is.
	for end := range strings.SplitSeq(s, "-") {
		r, _ := utf8.DecodeRuneInString(end)
		last := int64(r)
		if hex, ok := strings.CutPrefix(end, `\x{`); ok {
			hex, _, _ = strings.Cut(hex, "}")
			last, _ = strconv.ParseInt(hex, 16, 64)
		}
		in.pay(int(min(last, lastCased)) * foldPrice)
	}
}

// sizeOf estimates what a compiled pattern takes up, in bytes.
func sizeOf(re *syntax.Regexp) int {
	n := instrSize
	switch re.Op {
	case syntax.OpLiteral:
		n *= len(re.Rune)
	case syntax.OpCharClass:
		n += len(re.Rune) * runeSize
	}
	for _, sub := range re.Sub {
		n += sizeOf(sub)
	}
	if re.Op == syntax.OpRepeat {
		n *= max(re.Min, re.Max, 1)
	}
	return n
}

func (p *pattern) MatchString(s string) (ok bool) {
	start := time.Now()
	if p.size/instrSize*len(s) < quickMatch {
		ok = p.Regexp.MatchString(s)
	} else {
		ok = p.MatchReader(&reader{Reader: strings.NewReader(s), end: start.Add(p.in.matching)})
	}
	if p.in.matching -= time.Since(start); p.in.matching < 0 {
		panic(exhausted{})
	}
	return ok
}

// reader hands out a text until time is up.
type reader struct {
	*strings.Reader
	end time.Time
	n   int
}

func (r *reader) ReadRune() (rune, int, error) {
	if r.n++; r.n%1024 == 0 && time.Now().After(r.end) {
		panic(exhausted{})
	}
	return r.Reader.ReadRune()
}
