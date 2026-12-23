package api

// MaxAttachmentBytes is the largest decoded image the daemon accepts, and
// MaxAttachmentRequestBytes bounds the base64 JSON body that carries one.
const (
	MaxAttachmentBytes        = 8 << 20
	MaxAttachmentRequestBytes = 12 << 20
)

// NewImage is POST /v1/attachments: a base64 image upload.
type NewImage struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Data        string `json:"data"`
	// Ticket is the ticket the image is for: it goes when the ticket does.
	// An agent's is always its own.
	Ticket string `json:"ticket,omitempty"`
}

// Image is a stored image; URL is relative to the daemon's web server.
type Image struct {
	ID          string `json:"id"`
	URL         string `json:"url"`
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Size        int    `json:"size"`
}
