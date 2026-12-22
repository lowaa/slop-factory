package config

import (
	"errors"
	"os/user"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTheUserIsTheConfigsOrElseTheOSs(t *testing.T) {
	t.Parallel()
	known := func() (*user.User, error) { return &user.User{Username: "grace"}, nil }
	unknown := func() (*user.User, error) { return nil, errors.New("no such uid") }
	name, err := (&Config{User: "ada"}).userName(unknown)
	require.NoError(t, err)
	assert.Equal(t, "ada", name)
	name, err = (&Config{}).userName(known)
	require.NoError(t, err)
	assert.Equal(t, "grace", name)
	_, err = (&Config{}).userName(unknown)
	require.ErrorContains(t, err, "no such uid")
}
