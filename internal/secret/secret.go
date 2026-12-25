// Package secret provides a string type that cannot be printed, logged or
// JSON-encoded by accident. Call Reveal at the single point of use.
package secret

import (
	"encoding/json"
	"fmt"
	"log/slog"
)

// Redacted is what every implicit rendering of a String produces.
const Redacted = "[REDACTED]"

// String holds sensitive text. Its zero value is empty.
type String struct{ v string }

// New wraps v.
func New(v string) String { return String{v: v} }

// Reveal returns the raw value.
func (s String) Reveal() string { return s.v }

// Empty reports whether no value is set.
func (s String) Empty() bool { return s.v == "" }

// Format covers every fmt verb, including %#v and %x.
func (s String) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(Redacted)) }

// LogValue implements slog.LogValuer.
func (s String) LogValue() slog.Value { return slog.StringValue(Redacted) }

// MarshalJSON never emits the value.
func (s String) MarshalJSON() ([]byte, error) { return json.Marshal(Redacted) }

// UnmarshalJSON accepts a plain JSON string.
func (s *String) UnmarshalJSON(b []byte) error { return json.Unmarshal(b, &s.v) }
