package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWsgetInitCommands(t *testing.T) {
	version := "test-version"

	cmd := InitCommands(version)

	assert.NotNil(t, cmd)
	assert.Equal(t, "wsget url [flags]", cmd.Use)
	assert.Equal(t, "A command-line tool for interacting with WebSocket servers", cmd.Short)
	assert.Equal(t, longDescription, cmd.Long)
	assert.Equal(t, version, cmd.Version)
	assert.Equal(t, `wsget wss://ws.postman-echo.com/raw -r "Hello, world!"`, cmd.Example)

	insecureFlag := cmd.Flags().Lookup("insecure")
	assert.NotNil(t, insecureFlag)
	assert.Equal(t, "false", insecureFlag.DefValue)

	requestFlag := cmd.Flags().Lookup("request")
	assert.NotNil(t, requestFlag)
	assert.Equal(t, "", requestFlag.DefValue)

	outputFileFlag := cmd.Flags().Lookup("output")
	assert.NotNil(t, outputFileFlag)
	assert.Equal(t, "", outputFileFlag.DefValue)

	waitResponseFlag := cmd.Flags().Lookup("wait-resp")
	assert.NotNil(t, waitResponseFlag)
	assert.Equal(t, "-1", waitResponseFlag.DefValue)

	headersFlag := cmd.Flags().Lookup("header")
	assert.NotNil(t, headersFlag)
	assert.Equal(t, "[]", headersFlag.DefValue)

	inputFileFlag := cmd.Flags().Lookup("input")
	assert.NotNil(t, inputFileFlag)
	assert.Equal(t, "", inputFileFlag.DefValue)

	verboseFlag := cmd.Flags().Lookup("verbose")
	assert.NotNil(t, verboseFlag)
	assert.Equal(t, "false", verboseFlag.DefValue)
}

func TestInitCommands_HeaderFlag(t *testing.T) {
	const digest = `Authorization: Digest username="bob", response="x"`

	tests := []struct {
		name string
		args []string
		want []string
	}{
		{name: "not given", want: []string{}},
		{name: "commas and double quotes", args: []string{"-H", digest}, want: []string{digest}},
		{name: "comma", args: []string{"-H", "Cookie: a, b"}, want: []string{"Cookie: a, b"}},
		{name: "comma before what looks like a header", args: []string{"-H", "A: 1,B: 2"}, want: []string{"A: 1,B: 2"}},
		{name: "repeated", args: []string{"-H", "A: 1", "--header", "B: 2", "-H", "A: 3"}, want: []string{"A: 1", "B: 2", "A: 3"}},
		{name: "line break", args: []string{"-H", "A: 1\nB: 2"}, want: []string{"A: 1\nB: 2"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := InitCommands("test-version")

			require.NoError(t, cmd.ParseFlags(tt.args))

			headers, err := cmd.Flags().GetStringArray("header")

			require.NoError(t, err)
			assert.Equal(t, tt.want, headers)
		})
	}
}

func TestInitCommands_HeaderFlagHelp(t *testing.T) {
	usage := InitCommands("test-version").Flags().Lookup("header").Usage

	assert.Contains(t, usage, "The value is one header")
	assert.Contains(t, usage, "Repeat the flag to attach several headers")
}
