package agentfsm

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A field or a verdict left unset must not read as a real one.
func TestTheZeroValueNamesNoNoticeNoteOrVerdict(t *testing.T) {
	t.Parallel()
	for _, v := range []any{
		NoticeHandBack, NoticeDoneFailed,
		UserStalled, UserTurnFailed,
		attachNotLive, attachPending,
		handBackNotAttached, handBackGone,
		exitStale, exitEnding,
		settleAttached, settleFinish,
	} {
		assert.NotZerof(t, v, "%T", v)
	}
}
