package reads

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/lowaa/slop-factory/slop-bot/internal/state"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
)

// Permission shows the entire call or withholds approval. Never truncate, render a partial
// redaction as approvable, or fold duplicate JSON keys into a map.
func Permission(p *state.Permission, trees []state.Worktree) *pb.GetPermissionResponse {
	cwd := p.Cwd
	for _, w := range trees {
		if w.Path == cwd && cwd != "" {
			cwd = "worktree " + w.Repo + " (" + w.Branch + ")"
		}
	}
	if !safeMetadata(p.Tool) || !safeMetadata(cwd) || !safeMetadata(p.Reason) || !safeInput(p.Input) {
		return &pb.GetPermissionResponse{}
	}
	return &pb.GetPermissionResponse{CanAllow: true, Call: fmt.Sprintf("Tool · %s\nDirectory · %s\nReason · %s\nInput · %s", p.Tool, cwd, p.Reason, p.Input)}
}

func safeMetadata(s string) bool {
	return safeText(s) && !strings.ContainsAny(s, "\n\t\u2028\u2029")
}

func safeText(v string) bool {
	return display(v) == v && !strings.ContainsFunc(v, func(r rune) bool { return unicode.Is(unicode.Cf, r) || unicode.IsControl(r) && r != '\n' && r != '\t' })
}

func safeInput(raw []byte) bool {
	if len(raw) > 16384 || !json.Valid(raw) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	for {
		token, err := dec.Token()
		if err != nil {
			return err == io.EOF
		}
		if n, ok := token.(json.Number); ok && !safeText(n.String()) {
			return false
		}
		// Check decoded values too, including escaped characters. A command
		// field is expected here, unlike in a general transcript or log.
		if s, ok := token.(string); ok && (!safeText(s) || s != "command" && !safeText(s+":")) {
			return false
		}
	}
}
