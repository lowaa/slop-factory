package local

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMustJSONPanicsOnAValueThatCannotEncode(t *testing.T) {
	t.Parallel()
	assert.PanicsWithValue(t, "local: encoding chan int as JSON: json: unsupported type: chan int", func() {
		mustJSON(make(chan int))
	})
}
