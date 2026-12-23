package server

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/ticketing/api"
	pb "github.com/lowaa/slop-factory/ticketing/api/gen/sloptickets/v1"
	"github.com/lowaa/slop-factory/ticketing/ident"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

func TestRequestOfRefusesMissingOrBadRequestID(t *testing.T) {
	t.Parallel()
	_, err := requestOf("WhoAmI", &pb.WhoAmIRequest{})
	require.Error(t, err)
	require.Contains(t, err.Error(), "no request id")

	_, err = requestOf("EnsureWorkflow", &pb.EnsureWorkflowRequest{})
	require.ErrorIs(t, err, tickets.ErrInvalid)

	_, err = requestOf("EnsureWorkflow", &pb.EnsureWorkflowRequest{RequestId: strings.Repeat("x", maxRequestID+1)})
	require.ErrorIs(t, err, tickets.ErrInvalid)

	req, err := requestOf("EnsureWorkflow", &pb.EnsureWorkflowRequest{
		RequestId: "r1", By: api.EncodePrincipal(ident.UserPrincipal()), Workflow: api.EncodeWorkflow(nil),
	})
	require.NoError(t, err)
	require.Equal(t, "r1", req.ID)
}
