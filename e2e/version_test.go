//go:build e2e

package e2e

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestVersion_PrintsBuiltInVersion(t *testing.T) {
	res := runWsget(t, "--version")

	assert.Equal(t, 0, res.exitCode)
	assert.Equal(t, "wsget version "+testVersion+"\n", res.stdout)
	assert.Empty(t, res.stderr)
}
