package harness

// FileRef is the durable part of an input. A blank ticket denotes a
// private developer upload. Delivery is assigned by the server.
type FileRef struct {
	RevisionID string `json:"revision_id"`
	Ticket     string `json:"ticket,omitempty"`
	Delivery   string `json:"delivery,omitempty"`
}

const (
	Native      = "native"
	Staged      = "staged"
	Unsupported = "unsupported"
)

type FileCapabilities struct {
	NativeImages bool
	ToolFiles    bool
}

// File lives only for delivery. Paths and bytes never come from a prompt.
type File struct {
	FileRef
	MediaType string
	Path      string
	Data      []byte
}
