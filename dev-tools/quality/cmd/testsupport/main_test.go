package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lowaa/slop-factory/dev-tools/quality/internal/testmod"
)

func TestRunPrintsALineEach(t *testing.T) {
	dir := testmod.Write(t, map[string]string{
		"cmd/app/main.go":   "package main\n\nfunc main() {}\n",
		"fake/fake.go":      "package fake\n\nfunc New() {}\n",
		"user/user.go":      "package user\n",
		"user/user_test.go": "package user\n\nimport (\n\t\"testing\"\n\n\t\"example.com/scratch/fake\"\n)\n\nfunc TestUser(t *testing.T) { fake.New() }\n",
	})
	t.Setenv("GOWORK", "off")
	var out, errOut bytes.Buffer
	assert.Equal(t, 0, run([]string{dir}, &out, &errOut), errOut.String())
	assert.Equal(t, "fake/ package\nfake/fake.go New\n", out.String())
}

func TestRunRefusesMoreThanOneDirectory(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	assert.Equal(t, 2, run([]string{"a", "b"}, &out, &errOut))
	assert.Contains(t, errOut.String(), "usage")
	assert.Empty(t, out.String())
}

func TestRunFailsWhenTheModuleWontLoad(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	assert.Equal(t, 1, run([]string{t.TempDir()}, &out, &errOut))
	assert.Contains(t, errOut.String(), "testsupport:")
	assert.Empty(t, out.String())
}
