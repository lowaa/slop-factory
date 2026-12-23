package local

import (
	"encoding/json"
	"fmt"
)

// mustJSON encodes one of the store's own value types (tickets, changes,
// effects and workflow contexts) into its column. Those types contain only
// strings, numbers, slices and maps, so json.Marshal cannot fail; panicking
// here keeps a programming error from silently dropping owed work.
func mustJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("local: encoding %T as JSON: %v", v, err))
	}
	return string(raw)
}
