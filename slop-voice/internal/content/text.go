// Package content holds what a conversation is made of. Its types keep it
// in memory and out of anything printed: a transcript or a credential that
// ends up in a log call or an error by mistake prints as redacted.
package content

import (
	"fmt"
	"io"
	"log/slog"
)

const redacted = "[redacted]"

// Text is private text: a transcript, words to speak or a credential.
// Reveal is the only way to read it, so each use is easy to find.
type Text struct {
	// A pointer, as fmt doesn't call Format on a struct's unexported fields:
	// printing whatever holds a Text then shows an address.
	value *string
}

// NewText wraps s.
func NewText(s string) Text { return Text{value: &s} }

// Reveal returns the text itself. Never pass it to a logger or an error.
func (t Text) Reveal() string {
	if t.value == nil {
		return ""
	}
	return *t.value
}

// Empty reports whether there is no text.
func (t Text) Empty() bool { return t.Reveal() == "" }

// Format covers every verb, %#v and %x included, which String alone doesn't.
func (Text) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// String implements fmt.Stringer.
func (Text) String() string { return redacted }

// LogValue implements slog.LogValuer.
func (Text) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalText covers JSON, YAML and slog's JSON handler.
func (Text) MarshalText() ([]byte, error) { return []byte(redacted), nil }
