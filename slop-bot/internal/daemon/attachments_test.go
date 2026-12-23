package daemon

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

func TestAnUploadedImageIsServedBack(t *testing.T) {
	t.Parallel()
	d := newWebDaemon(t, "")
	upload := func(contentType, data string) (int, *api.Image) {
		in, err := json.Marshal(&api.NewImage{Filename: "a.png", ContentType: contentType, Data: data})
		require.NoError(t, err)
		res, body := d.ask(http.MethodPost, "/kanban/v1/attachments", string(in))
		var out api.Image
		require.NoError(t, json.Unmarshal([]byte(body), &out))
		return res.StatusCode, &out
	}
	const png = "iVBORw0KGgo=" // the eight bytes a PNG starts with
	status, img := upload("Image/PNG; x=y", png)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, 8, img.Size)
	_, again := upload("image/png", png)
	assert.Equal(t, img.ID, again.ID, "the same image is stored once")

	res, body := d.ask(http.MethodGet, img.URL, "")
	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, "\x89PNG\r\n\x1a\n", body)
	assert.Equal(t, "image/png", res.Header.Get("Content-Type"))
	assert.Equal(t, "nosniff", res.Header.Get("X-Content-Type-Options"))

	for name, in := range map[string][2]string{"a type it doesn't take": {"image/svg+xml", png}, "not base64": {"image/png", "*"}, "empty": {"image/png", ""}} {
		status, _ := upload(in[0], in[1])
		assert.GreaterOrEqual(t, status, 400, name)
	}
}

func TestOnlyStoredImagesAreServed(t *testing.T) {
	t.Parallel()
	d := newWebDaemon(t, "")
	d.storeImage()
	secret := filepath.Join(filepath.Dir(d.attachmentsDir), "0123456789abcdee.png")
	require.NoError(t, os.WriteFile(secret, []byte("private"), 0o600))
	assert.Equal(t, http.StatusOK, d.status("/v1/attachments/"+image))
	for _, id := range []string{"", "0123456789abcdee.png", "..%2f0123456789abcdee.png", "x/" + image, image + ".txt", "0123456789ABCDEF.png", "short.png"} {
		assert.Equal(t, http.StatusNotFound, d.status("/v1/attachments/"+id), "%q", id)
	}
	res, _ := d.ask(http.MethodPost, "/v1/attachments/"+image, "")
	assert.Equal(t, http.StatusNotFound, res.StatusCode, "reading is all there is")
}
