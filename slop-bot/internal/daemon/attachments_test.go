package daemon

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOnlyStoredImagesAreServed(t *testing.T) {
	t.Parallel()
	d := newWebDaemon(t, "")
	d.storeImage()
	secret := filepath.Join(filepath.Dir(d.attachmentsDir), "0123456789abcdee.png")
	require.NoError(t, os.WriteFile(secret, []byte("private"), 0o600))
	assert.Equal(t, http.StatusOK, d.status("/v1/attachments/"+storedImage))
	for _, id := range []string{"", "0123456789abcdee.png", "..%2f0123456789abcdee.png", "x/" + storedImage, storedImage + ".txt", "0123456789ABCDEF.png", "short.png"} {
		assert.Equal(t, http.StatusNotFound, d.status("/v1/attachments/"+id), "%q", id)
	}
	res, _ := d.ask(http.MethodPost, "/v1/attachments/"+storedImage, "")
	assert.Equal(t, http.StatusNotFound, res.StatusCode, "reading is all there is")
}
