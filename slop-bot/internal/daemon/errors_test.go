package daemon

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	ticketapi "github.com/lowaa/slop-factory/ticketing/api"
)

// The CLI must say to upgrade the ticket server, not report a fault here.
func TestAnOlderTicketServersRefusalHasACode(t *testing.T) {
	t.Parallel()
	got := ErrorCodes().For(fmt.Errorf("%w (unknown field)", ticketapi.ErrUnsupported))
	assert.Equal(t, "ticket_server_too_old", got.Code)
	assert.Equal(t, http.StatusNotImplemented, got.Status)
}
