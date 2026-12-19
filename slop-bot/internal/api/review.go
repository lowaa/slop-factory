package api

// ReviewCommand is the dev/reviewer hand-off command: Action is "submit",
// "approve" or "request-changes"; PR is the pull request URL for submit;
// Note is recorded on the ticket.
type ReviewCommand struct {
	Action string `json:"action"`
	PR     string `json:"pr,omitempty"`
	Note   string `json:"note,omitempty"`
}
