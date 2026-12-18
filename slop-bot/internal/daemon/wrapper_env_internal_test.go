package daemon

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWrapperEnvCarriesHomeAndPathsTheWrapperNeeds(t *testing.T) {
	vals := map[string]string{
		"HOME": "/home/u", "PATH": "/usr/bin", "XDG_CONFIG_HOME": "/home/u/.config",
		"SECRET_TOKEN": "nope", "SSH_AUTH_SOCK": "/agent", "HTTPS_PROXY": "http://proxy.invalid", "TMPDIR": "/tmp",
	}
	lookup := func(k string) (string, bool) { v, ok := vals[k]; return v, ok }

	env := wrapperEnv(lookup)

	assert.ElementsMatch(t, []string{"HOME=/home/u", "PATH=/usr/bin", "XDG_CONFIG_HOME=/home/u/.config"}, env,
		"only the wrapper's variables that the daemon has are passed")
}
