package rpcdriver

import (
	"bytes"
	"encoding/json"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
)

// DecodeKnown decodes a JSON line into rec, and reports a record kind its
// codec has never heard of (Wire.Unknown): kind reads rec's once decoded.
func DecodeKnown(line []byte, w *Wire, rec any, kind func() string, known map[string]bool) error {
	if err := json.Unmarshal(line, rec); err != nil {
		return err
	}
	if k := kind(); !known[k] {
		w.Unknown(k)
	}
	return nil
}

// DecodePrefix is an Oversizer for a codec whose records are JSON objects:
// decode, the codec's Decode, gets the fields whole in prefix as a record
// of their own (PrefixObject), or nothing happens when there are none.
func DecodePrefix(prefix []byte, w *Wire, decode func([]byte, *Wire) ([]harness.Event, error)) ([]harness.Event, error) {
	b := PrefixObject(prefix)
	if b == nil {
		return nil, nil
	}
	return decode(b, w)
}

// PrefixObject is the JSON object of the top-level fields that are whole in
// prefix, the start of a longer line (those before the one it cuts), or nil
// when there are none.
func PrefixObject(prefix []byte) []byte {
	fields := prefixFields(prefix)
	if len(fields) == 0 {
		return nil
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return nil
	}
	return b
}

func prefixFields(prefix []byte) map[string]json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(prefix))
	fields := map[string]json.RawMessage{}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return fields
	}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			break
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			break
		}
		fields[key] = v
	}
	return fields
}
