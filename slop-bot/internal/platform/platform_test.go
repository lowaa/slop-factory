package platform_test

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/slop-bot/internal/platform"
)

func TestServiceManagerPerOS(t *testing.T) {
	t.Parallel()
	assert.True(t, platform.Linux.HasSystemd())
	assert.False(t, platform.Linux.HasLaunchd())
	assert.True(t, platform.Darwin.HasLaunchd())
	assert.False(t, platform.Darwin.HasSystemd())
	assert.False(t, platform.OS("freebsd").HasSystemd() || platform.OS("freebsd").HasLaunchd())
}

func TestCurrentIsTheRuntimesOS(t *testing.T) {
	t.Parallel()
	assert.Equal(t, platform.OS(runtime.GOOS), platform.Current())
}
