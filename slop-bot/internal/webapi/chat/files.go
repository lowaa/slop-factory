package chat

import (
	"github.com/google/uuid"
	"github.com/lowaa/slop-factory/slop-bot/internal/conversation"
	"github.com/lowaa/slop-factory/slop-bot/internal/fileinput"
	"github.com/lowaa/slop-factory/slop-bot/internal/harness"
	pb "github.com/lowaa/slop-factory/slop-bot/internal/webapi/gen/slopbot/web/v1"
)

func References(items []*pb.ArtifactRef) ([]harness.FileRef, error) {
	if len(items) > fileinput.Limit {
		return nil, conversation.ErrInvalid
	}
	var refs []harness.FileRef
	for _, ref := range items {
		if uuid.Validate(ref.GetRevisionId()) != nil {
			return nil, conversation.ErrInvalid
		}
		refs = append(refs, harness.FileRef{RevisionID: ref.RevisionId, Ticket: ref.Ticket})
	}
	return refs, nil
}

func Artifacts(refs []harness.FileRef) []*pb.ArtifactRef {
	var out []*pb.ArtifactRef
	for _, ref := range refs {
		out = append(out, &pb.ArtifactRef{RevisionId: ref.RevisionID, Ticket: ref.Ticket, Delivery: ref.Delivery})
	}
	return out
}
