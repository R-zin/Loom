package schema

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Pointer is a parsed JSON Pointer (RFC 6901). As an extension, the token "*"
// applied to an array selects from each of its elements.
type Pointer []string

// ParsePointer parses "" (the whole document) or "/a/b/0".
func ParsePointer(s string) (Pointer, error) {
	if s == "" {
		return nil, nil
	}
	if s[0] != '/' {
		return nil, errors.New(`must be empty or start with "/"`)
	}
	toks := strings.Split(s[1:], "/")
	if len(toks) > 32 {
		return nil, errors.New("is too deep")
	}
	for i, t := range toks {
		if strings.Contains(strings.NewReplacer("~0", "", "~1", "").Replace(t), "~") {
			return nil, fmt.Errorf("has an invalid escape in %q", t)
		}
		toks[i] = strings.NewReplacer("~1", "/", "~0", "~").Replace(t)
	}
	return toks, nil
}

// Lookup returns the value p refers to within a document from Decode.
func (p Pointer) Lookup(v any) (any, bool) {
	for i, tok := range p {
		switch node := v.(type) {
		case map[string]any:
			child, ok := node[tok]
			if !ok {
				return nil, false
			}
			v = child
		case []any:
			if tok == "*" {
				out := make([]any, 0, len(node))
				for _, el := range node {
					if x, ok := p[i+1:].Lookup(el); ok {
						out = append(out, x)
					}
				}
				return out, true
			}
			n, err := strconv.Atoi(tok)
			if err != nil || n < 0 || n >= len(node) || strconv.Itoa(n) != tok {
				return nil, false
			}
			v = node[n]
		default:
			return nil, false
		}
	}
	return v, true
}
