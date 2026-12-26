//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// serverDomain is the host of the servers the tests start.
	serverDomain = "127.0.0.1"
	// otherDomain is a host no test connects to.
	otherDomain = "example.com"
	// endingDomain is not the host of the servers, but the host ends with the same characters.
	endingDomain = "7.0.0.1"
)

// macroFile returns the content of a macro file for domain with one macro, name, that runs commands.
// The commands are written as they are: one that is not a plain YAML string must come quoted.
func macroFile(domain, name string, commands ...string) string {
	content := "version: \"1\"\ndomains:\n  - " + domain + "\nmacro:\n  " + name + ":\n"
	for _, command := range commands {
		content += "    - " + command + "\n"
	}

	return content
}

// macroPath returns the path of the macro file called name in configDir.
func macroPath(configDir, name string) string {
	return filepath.Join(configDir, "macro", name)
}

// writeMacro saves content as the macro file called name in configDir.
func writeMacro(t *testing.T, configDir, name, content string) {
	t.Helper()

	path := macroPath(configDir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func TestMacro_RunsInScriptWithArguments(t *testing.T) {
	srv := startServer(t, echo)
	configDir := t.TempDir()

	writeMacro(t, configDir, "greet.yaml", macroFile(serverDomain, "greet",
		`'send {"to":"{{index .Args 0}}","from":"{{index .Args 1}}"}'`,
		"wait 5",
	))

	res := runWsgetIn(t, configDir, srv.url, "-i", writeScript(t, "greet Alice Bob", "greet Carol Dave", "exit"))

	assertSuccess(t, res, "")
	assert.Equal(t, []message{
		text(`{"to":"Alice","from":"Bob"}`),
		text(`{"to":"Carol","from":"Dave"}`),
	}, srv.messages())
}

func TestMacro_MatchesHostInAnyCase(t *testing.T) {
	tests := []struct {
		name   string
		host   string
		domain string
	}{
		{name: "capital letters in the URL", host: "LOCALHOST", domain: "localhost"},
		{name: "capital letters in the macro file", host: "localhost", domain: "LocalHost"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, echo)
			configDir := t.TempDir()

			writeMacro(t, configDir, "greet.yaml", macroFile(tt.domain, "greet", "send hello", "wait 5"))

			url := strings.Replace(srv.url, serverDomain, tt.host, 1)
			res := runWsgetIn(t, configDir, url, "-i", writeScript(t, "greet", "exit"))

			assertSuccess(t, res, "")
			assert.Equal(t, []message{text("hello")}, srv.messages())
		})
	}
}

func TestMacro_ForOtherDomainIsUnknown(t *testing.T) {
	tests := []struct {
		name   string
		domain string
		// matching tells that the config directory also has a macro file for the server's host.
		matching bool
	}{
		{name: "no macro for the host", domain: otherDomain},
		{name: "another macro for the host", domain: otherDomain, matching: true},
		{name: "domain that only shares the ending of the host", domain: endingDomain},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, silent)
			configDir := t.TempDir()

			writeMacro(t, configDir, "other.yaml", macroFile(tt.domain, "greet", "send hello"))

			if tt.matching {
				writeMacro(t, configDir, "matching.yaml", macroFile(serverDomain, "part", "send bye"))
			}

			res := runWsgetIn(t, configDir, srv.url, "-i", writeScript(t, "greet", "exit"))

			assertSessionFailure(t, res, "unknown command: greet")
			assert.Empty(t, res.stdout)
			assert.Empty(t, srv.messages())
		})
	}
}

func TestMacro_InvalidFileFailsSession(t *testing.T) {
	tests := []struct {
		name    string
		content string
		reason  string
	}{
		{name: "null document", content: "null\n", reason: "unsupported macro version: "},
		{name: "empty domain", content: macroFile(`""`, "greet", "send hello"), reason: "empty domain is not allowed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, silent)
			configDir := t.TempDir()

			writeMacro(t, configDir, "invalid.yaml", tt.content)

			res := runWsgetIn(t, configDir, srv.url, "-i", writeScript(t, "exit"))

			assertFailure(t, res, "invalid.yaml: "+tt.reason)
			assert.Empty(t, srv.messages())
		})
	}
}

func TestConfigDir_ChosenForSession(t *testing.T) {
	envDir, flagDir := t.TempDir(), t.TempDir()

	writeMacro(t, envDir, "where.yaml", macroFile(serverDomain, "where", "send from the variable", "wait 5"))
	writeMacro(t, flagDir, "where.yaml", macroFile(serverDomain, "where", "send from the flag", "wait 5"))

	tests := []struct {
		name string
		want string
		args []string
	}{
		{name: "WSGET_CONFIG_DIR", want: "from the variable"},
		{name: "-c wins over WSGET_CONFIG_DIR", args: []string{"-c", flagDir}, want: "from the flag"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, echo)

			args := append([]string{srv.url, "-i", writeScript(t, "where", "exit")}, tt.args...)
			res := runWsgetIn(t, envDir, args...)

			assertSuccess(t, res, "")
			assert.Equal(t, []message{text(tt.want)}, srv.messages())
		})
	}
}

func TestConfigDir_CreatedForOwnerOnly(t *testing.T) {
	tests := []struct {
		args func(t *testing.T) []string
		name string
	}{
		{name: "by a session", args: func(t *testing.T) []string {
			t.Helper()

			return []string{startServer(t, push()).url}
		}},
		{name: "by a download", args: func(t *testing.T) []string {
			t.Helper()

			return []string{"download", serveMacro(t, macroFile(serverDomain, "greet", "send hello")), "-n", "greet.yaml"}
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configDir := filepath.Join(t.TempDir(), "config")

			res := runWsgetIn(t, configDir, tt.args(t)...)

			require.Equal(t, 0, res.exitCode, res.output())

			info, err := os.Stat(configDir)
			require.NoError(t, err)
			assert.Equal(t, os.ModeDir|0o700, info.Mode())
		})
	}
}
