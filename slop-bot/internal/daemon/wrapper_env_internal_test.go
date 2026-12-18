package daemon

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWrapperEnvCarriesHomeAndPathsTheWrapperNeeds(t *testing.T) {
	vals := map[string]string{
		"HOME": "/home/u", "PATH": "/usr/bin", "XDG_CONFIG_HOME": "/home/u/.config",
		"SECRET_TOKEN": "nope",
	}
	lookup := func(k string) (string, bool) { v, ok := vals[k]; return v, ok }

	env := wrapperEnv(lookup)

	assert.Contains(t, env, "HOME=/home/u", "without HOME the wrapper fails before starting the harness")
	assert.Contains(t, env, "PATH=/usr/bin")
	assert.Contains(t, env, "XDG_CONFIG_HOME=/home/u/.config")
	assert.NotContains(t, env, "SECRET_TOKEN=nope", "only the names the wrapper needs are passed")
	assert.Len(t, env, 3, "names the daemon doesn't have are left out")
}
