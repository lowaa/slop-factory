package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepoRequiredChecks(t *testing.T) {
	t.Parallel()

	t.Run("list is parsed in order", func(t *testing.T) {
		t.Parallel()
		cfg, err := parse(t, `repos:
  - name: app
    path: /src/app
    required_checks: [build, "test (linux)", lint]
`)
		require.NoError(t, err)
		require.Len(t, cfg.Repos, 1)
		assert.Equal(t, []string{"build", "test (linux)", "lint"}, cfg.Repos[0].RequiredChecks)
	})

	t.Run("absent means none", func(t *testing.T) {
		t.Parallel()
		cfg, err := parse(t, `repos:
  - {name: app, path: /src/app}
`)
		require.NoError(t, err)
		require.Len(t, cfg.Repos, 1)
		assert.Empty(t, cfg.Repos[0].RequiredChecks)
	})

	for name, tc := range map[string]struct {
		yml  string
		want string
	}{
		"blank name": {
			yml:  "repos:\n  - {name: app, path: /src/app, required_checks: ['  ']}\n",
			want: "repos[0].required_checks[0]: is empty",
		},
		"empty name": {
			yml:  "repos:\n  - {name: app, path: /src/app, required_checks: ['']}\n",
			want: "repos[0].required_checks[0]: is empty",
		},
		"listed twice": {
			yml:  "repos:\n  - {name: app, path: /src/app, required_checks: [build, test, build]}\n",
			want: `repos[0].required_checks[2]: "build" is listed twice`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parse(t, tc.yml)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}
