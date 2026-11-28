package servicetest_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lowaa/slop-factory/slop-bot/internal/execx"
	"github.com/lowaa/slop-factory/slop-bot/internal/service/servicetest"
)

func run(r *servicetest.Runner, path string, args ...string) (*execx.Result, error) {
	return r.Run(context.Background(), &execx.Command{Path: path, Args: args})
}

// A command nobody answered fails the code that ran it, so a service that
// issues one the test didn't expect can't pass by luck.
func TestARunnerFailsClosedOnAnUnansweredCommand(t *testing.T) {
	t.Parallel()
	r := servicetest.NewRunner()
	r.AnswerOK("systemctl --user show-environment")
	r.Answer("echo hi", &execx.Result{Stdout: "hi\n"})

	res, err := run(r, "systemctl", "--user", "show-environment")
	require.NoError(t, err)
	assert.Empty(t, res.Stdout)
	res, err = run(r, "echo", "hi")
	require.NoError(t, err)
	assert.Equal(t, "hi\n", res.Stdout)

	_, err = run(r, "systemctl", "--user", "reboot")
	require.ErrorContains(t, err, "no answer")
	assert.Equal(t, []string{"systemctl --user show-environment", "echo hi", "systemctl --user reboot"}, r.Calls(),
		"an unanswered command is still recorded")
}

func TestAnExactAnswerBeatsAnOKPrefix(t *testing.T) {
	t.Parallel()
	r := servicetest.NewRunner()
	r.AnswerOKPrefix("launchctl bootstrap ")
	r.Fail("launchctl bootstrap gui/1 /x.plist", assert.AnError)

	_, err := run(r, "launchctl", "bootstrap", "gui/1", "/y.plist")
	require.NoError(t, err)
	_, err = run(r, "launchctl", "bootstrap", "gui/1", "/x.plist")
	require.ErrorIs(t, err, assert.AnError)
}

// The fake finds every command as named: no test's service command should
// depend on the machine's PATH.
func TestLookPathFindsEveryCommandAsNamed(t *testing.T) {
	t.Parallel()
	got, err := servicetest.NewRunner().LookPath("systemctl")
	require.NoError(t, err)
	assert.Equal(t, "systemctl", got)
}
