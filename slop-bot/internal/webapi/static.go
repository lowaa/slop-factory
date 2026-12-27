//go:build !cli_only

package webapi

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// staticFiles serves the packaged files that are the same for everyone. Its
// set is fixed when it is made, so no request can add to what it keeps.
type staticFiles map[string]*staticFile

// staticFile keeps what is made of a file the first time it is asked for.
type staticFile struct {
	read func() []byte
	hash func() string
	// zipped is nil for a file that gzip doesn't shrink.
	zipped func() []byte
}

// newStaticFiles takes every file but the documents, which differ by request
// and carry a nonce: a compressed secret can leak through its length.
func newStaticFiles(files fs.FS, compress func([]byte) []byte, documents ...string) staticFiles {
	static := staticFiles{}
	must(fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		read := func() []byte {
			data, err := fs.ReadFile(files, name)
			must(err)
			return data
		}
		static["/"+name] = &staticFile{
			read: read,
			hash: sync.OnceValue(func() string {
				sum := sha256.Sum256(read())
				return hex.EncodeToString(sum[:16])
			}),
			zipped: sync.OnceValue(func() []byte {
				data := read()
				if small := compress(data); len(small) < len(data) {
					return small
				}
				return nil
			}),
		}
		return nil
	}))
	for _, path := range documents {
		delete(static, path)
	}
	return static
}

func gzipped(data []byte) []byte {
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	_, err := z.Write(data)
	must(err)
	must(z.Close())
	return bytes.Clone(out.Bytes())
}

func (f *staticFile) serve(w http.ResponseWriter, r *http.Request, name string) {
	h := w.Header()
	h.Add("Vary", "Accept-Encoding")
	if acceptsGzip(r.Header.Values("Accept-Encoding")) {
		if data := f.zipped(); data != nil {
			h.Set("Content-Encoding", "gzip")
			h.Set("ETag", `"`+f.hash()+`-gzip"`)
			http.ServeContent(&sizedWriter{ResponseWriter: w, size: len(data)}, r, name, time.Time{}, bytes.NewReader(data))
			return
		}
	}
	h.Set("ETag", `"`+f.hash()+`"`)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(f.read()))
}

// sizedWriter gives a whole encoded answer its length, which ServeContent
// leaves out. Setting it beforehand would also put it on a 412, which has no
// body.
type sizedWriter struct {
	http.ResponseWriter
	size int
}

func (w *sizedWriter) WriteHeader(code int) {
	if code == http.StatusOK {
		w.Header().Set("Content-Length", strconv.Itoa(w.size))
	}
	w.ResponseWriter.WriteHeader(code)
}

// acceptsGzip reads an Accept-Encoding header. What it can't read is a no:
// every client can take the plain file.
func acceptsGzip(values []string) bool {
	wildcard := false
	for item := range strings.SplitSeq(strings.Join(values, ","), ",") {
		coding, params, _ := strings.Cut(item, ";")
		switch strings.ToLower(strings.TrimSpace(coding)) {
		case "gzip":
			// Named outright, it overrides any wildcard.
			return wanted(params)
		case "*":
			wildcard = wanted(params)
		}
	}
	return wildcard
}

func wanted(params string) bool {
	if strings.TrimSpace(params) == "" {
		return true
	}
	key, value, _ := strings.Cut(params, "=")
	q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	return err == nil && q > 0 && strings.EqualFold(strings.TrimSpace(key), "q")
}
