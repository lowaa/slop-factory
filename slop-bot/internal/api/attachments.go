package api

// NewImage is POST /v1/attachments: a base64 image upload.
type NewImage struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Data        string `json:"data"`
}

// Image is a stored image; URL is relative to the daemon's web server.
type Image struct {
	ID          string `json:"id"`
	URL         string `json:"url"`
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Size        int    `json:"size"`
}
