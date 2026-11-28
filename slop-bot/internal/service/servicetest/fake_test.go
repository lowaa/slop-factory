package servicetest_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/service"
	"github.com/lowaa/slop-factory/slop-bot/internal/service/servicetest"
)

// A command nobody answered fails the code that ran it, so a service that
// issues one the test didn't expect can't pass by luck.
func TestARunnerFailsClosedOnAnUnansweredCommand(t *testing.T) {
	t.Parallel()
	r := servicetest.NewRunner()
	r.AnswerOK("systemctl --user show-environment")
	r.Answer("echo hi", &service.Result{Stdout: "hi\n"})
	ctx := context.Background()

	res, err := r.Run(ctx, "systemctl", "--user", "show-environment")
	require.NoError(t, err)
	assert.Empty(t, res.Stdout)
	res, err = r.Run(ctx, "echo", "hi")
	require.NoError(t, err)
	assert.Equal(t, "hi\n", res.Stdout)

	_, err = r.Run(ctx, "systemctl", "--user", "reboot")
	require.ErrorContains(t, err, "no answer")
	assert.Equal(t, []string{"systemctl --user show-environment", "echo hi", "systemctl --user reboot"}, r.Calls(),
		"an unanswered command is still recorded")
}

func TestAnExactAnswerBeatsAnOKPrefix(t *testing.T) {
	t.Parallel()
	r := servicetest.NewRunner()
	r.AnswerOKPrefix("launchctl bootstrap ")
	r.Fail("launchctl bootstrap gui/1 /x.plist", assert.AnError)
	ctx := context.Background()

	_, err := r.Run(ctx, "launchctl", "bootstrap", "gui/1", "/y.plist")
	require.NoError(t, err)
	_, err = r.Run(ctx, "launchctl", "bootstrap", "gui/1", "/x.plist")
	require.ErrorIs(t, err, assert.AnError)
}
