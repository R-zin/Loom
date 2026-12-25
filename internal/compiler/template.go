package compiler

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A path template is a sequence of segments. Each is literal text mixed with
// {name} parameters; a final {name...} may expand to several segments.
type template struct {
	segments [][]part
	names    []string
}

type part struct {
	literal string
	param   string
	multi   bool
}

var (
	literalRE = regexp.MustCompile(`^[A-Za-z0-9._~!$&'()*+,;=:@-]*$`)
	paramRE   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)
)

func parseTemplate(s string) (*template, error) {
	if !strings.HasPrefix(s, "/") {
		return nil, errors.New(`must start with "/"`)
	}
	if len(s) > 2048 {
		return nil, errors.New("is too long")
	}
	t := &template{}
	raw := strings.Split(s[1:], "/")
	seen := map[string]bool{}
	for i, seg := range raw {
		last := i == len(raw)-1
		if seg == "" && !last {
			return nil, errors.New("must not contain empty segments")
		}
		var parts []part
		for rest := seg; rest != ""; {
			lit, after, found := strings.Cut(rest, "{")
			if !literalRE.MatchString(lit) {
				return nil, fmt.Errorf("segment %q contains a character that is not allowed; pass such text as a parameter", seg)
			}
			if lit != "" {
				parts = append(parts, part{literal: lit})
			}
			if !found {
				break
			}
			name, tail, closed := strings.Cut(after, "}")
			if !closed {
				return nil, fmt.Errorf("segment %q has an unclosed parameter", seg)
			}
			name, multi := strings.CutSuffix(name, "...")
			if !paramRE.MatchString(name) {
				return nil, fmt.Errorf("segment %q has an invalid parameter name", seg)
			}
			if seen[name] {
				return nil, fmt.Errorf("parameter %q appears twice", name)
			}
			if multi && (!last || seg != "{"+name+"...}") {
				return nil, fmt.Errorf("{%s...} must be the whole last segment", name)
			}
			seen[name] = true
			t.names = append(t.names, name)
			parts = append(parts, part{param: name, multi: multi})
			rest = tail
		}
		if len(parts) == 1 && parts[0].param == "" && dotSegment(seg) {
			return nil, errors.New("must not contain dot segments")
		}
		t.segments = append(t.segments, parts)
	}
	return t, nil
}

// expand substitutes values and returns the percent-encoded path. It assumes
// the upstream may decode more eagerly than RFC 3986 allows, so a value may not
// contain anything that turns into a separator or dot segment when decoded.
func (t *template) expand(values map[string]string) (string, error) {
	var out strings.Builder
	for _, seg := range t.segments {
		out.WriteByte('/')
		var plain strings.Builder
		for _, p := range seg {
			switch v := values[p.param]; {
			case p.param == "":
				out.WriteString(p.literal)
				plain.WriteString(p.literal)
			case p.multi:
				for i, s := range strings.Split(v, "/") {
					if err := checkSegment(s); err != nil {
						return "", fmt.Errorf("%s: %w", p.param, err)
					}
					if i > 0 {
						out.WriteByte('/')
					}
					out.WriteString(url.PathEscape(s))
				}
				plain.WriteString("x") // each part was checked above
			default:
				if err := checkSegment(v); err != nil {
					return "", fmt.Errorf("%s: %w", p.param, err)
				}
				out.WriteString(url.PathEscape(v))
				plain.WriteString(v)
			}
		}
		// "{a}{b}" must not add up to ".." either.
		if dotSegment(plain.String()) {
			return "", errors.New("parameters combine into a dot segment")
		}
	}
	return out.String(), nil
}

var errTraversal = errors.New("must not contain path separators or dot segments, even percent-encoded")

func checkSegment(s string) error {
	if s == "" {
		return errors.New("must not be empty")
	}
	if len(s) > 1024 {
		return errors.New("is too long")
	}
	for range 4 { // look through repeated percent-encoding
		if !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) {
			return errors.New("must be printable UTF-8 text")
		}
		if strings.ContainsAny(s, `/\`) || dotSegment(s) {
			return errTraversal
		}
		dec, err := url.PathUnescape(s)
		if err != nil || dec == s {
			return nil
		}
		s = dec
	}
	return errTraversal // encoded more often than any honest value
}

// dotSegment also catches "..;x", which some Java servers treat as "..".
func dotSegment(s string) bool {
	s, _, _ = strings.Cut(s, ";")
	return s == "." || s == ".."
}
