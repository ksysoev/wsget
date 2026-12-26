//go:build e2e

package e2e

import (
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
)

func TestRequest_PrintsReplyAndExits(t *testing.T) {
	srv := startServer(t, echo)

	res := runWsget(t, srv.url, "-r", "hello from e2e", "-w", "5")

	assert.Equal(t, 0, res.exitCode)
	assert.Equal(t, "->\nhello from e2e\n<-\nhello from e2e\n", res.stdout)
	assert.Empty(t, res.stderr)
	assert.Equal(t, []message{{kind: websocket.MessageText, data: "hello from e2e"}}, srv.messages())
}
