package macro

import (
	"os"
	"strings"
	"testing"

	"github.com/ksysoev/wsget/pkg/core"
	"github.com/ksysoev/wsget/pkg/core/command"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewMacro(t *testing.T) {
	tests := []struct {
		name    string
		want    *Repo
		domains []string
	}{
		{
			name:    "empty domains",
			domains: []string{},
			want: &Repo{
				macro:   make(map[string]*command.Templates),
				domains: []string{},
			},
		},
		{
			name:    "non-empty domains",
			domains: []string{"example.com", "google.com"},
			want: &Repo{
				macro:   make(map[string]*command.Templates),
				domains: []string{"example.com", "google.com"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := New(tt.domains); got == nil {
				t.Errorf("New() = %v, want non-nil", got)
			} else if len(got.macro) != 0 {
				t.Errorf("New() = %v, want empty macro map", got)
			} else if len(got.domains) != len(tt.domains) {
				t.Errorf("New() = %v, want domains %v", got, tt.domains)
			}
		})
	}
}
func TestMacro_AddCommands(t *testing.T) {
	tests := []struct {
		name        string
		macro       *Repo
		commandName string
		commands    []string
		wantErr     bool
	}{
		{
			name:        "add new macro",
			macro:       New([]string{}),
			commandName: "test",
			commands:    []string{"edit hello"},
			wantErr:     false,
		},
		{
			name:        "add existing macro",
			macro:       &Repo{macro: map[string]*command.Templates{"test": nil}},
			commandName: "test",
			commands:    []string{"send hello"},
			wantErr:     true,
		},
		{
			name:        "empty macro",
			macro:       New([]string{}),
			commandName: "test",
			commands:    []string{},
			wantErr:     true,
		},
		{
			name:        "single command macro",
			macro:       New([]string{}),
			commandName: "test",
			commands:    []string{"exit hello"},
			wantErr:     false,
		},
		{
			name:        "multi command macro",
			macro:       New([]string{}),
			commandName: "test",
			commands:    []string{"send hello", "wait 5"},
			wantErr:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.macro.AddCommands(tt.commandName, tt.commands)
			if (err != nil) != tt.wantErr {
				t.Errorf("Repo.AddCommands() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
func TestMacro_Merge(t *testing.T) {
	tests := []struct {
		macro       *Repo
		otherMacro  *Repo
		name        string
		expectedLen int
		wantErr     bool
	}{
		{
			name: "merge empty macro with empty macro",
			macro: &Repo{
				macro:   make(map[string]*command.Templates),
				domains: []string{},
			},
			otherMacro: &Repo{
				macro:   make(map[string]*command.Templates),
				domains: []string{},
			},
			wantErr:     false,
			expectedLen: 0,
		},
		{
			name: "merge non-empty macro with empty macro",
			macro: &Repo{
				macro: map[string]*command.Templates{
					"test": nil,
				},
				domains: []string{},
			},
			otherMacro: &Repo{
				macro:   make(map[string]*command.Templates),
				domains: []string{},
			},
			wantErr:     false,
			expectedLen: 1,
		},
		{
			name: "merge empty macro with non-empty macro",
			macro: &Repo{
				macro:   make(map[string]*command.Templates),
				domains: []string{},
			},
			otherMacro: &Repo{
				macro: map[string]*command.Templates{
					"test": nil,
				},
				domains: []string{},
			},
			wantErr:     false,
			expectedLen: 1,
		},
		{
			name: "merge non-empty macro with non-empty macro",
			macro: &Repo{
				macro: map[string]*command.Templates{
					"test": nil,
				},
				domains: []string{},
			},
			otherMacro: &Repo{
				macro: map[string]*command.Templates{
					"test2": nil,
				},
				domains: []string{},
			},
			wantErr:     false,
			expectedLen: 2,
		},
		{
			name: "merge macro with duplicate macro name",
			macro: &Repo{
				macro: map[string]*command.Templates{
					"test": nil,
				},
				domains: []string{},
			},
			otherMacro: &Repo{
				macro: map[string]*command.Templates{
					"test": nil,
				},
				domains: []string{},
			},
			wantErr:     true,
			expectedLen: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.macro.merge(tt.otherMacro)
			if (err != nil) != tt.wantErr {
				t.Errorf("Repo.merge() error = %v, wantErr %v", err, tt.wantErr)
			} else if len(tt.macro.macro) != tt.expectedLen {
				t.Errorf("Repo.merge() expected length of macro map = %d, got %d", tt.expectedLen, len(tt.macro.macro))
			}
		})
	}
}
func TestMacro_Get(t *testing.T) {
	testTemplate, _ := command.NewMacro([]string{"exit"})
	tests := []struct {
		name    string
		macro   *Repo
		cmdName string
		wantCmd core.Executer
		errMsg  string
		wantErr bool
	}{
		{
			name:    "get existing command",
			macro:   &Repo{macro: map[string]*command.Templates{"test": testTemplate}},
			cmdName: "test",
			wantCmd: command.NewExit(),
			wantErr: false,
			errMsg:  "",
		},
		{
			name:    "get non-existing command",
			macro:   &Repo{macro: map[string]*command.Templates{}},
			cmdName: "test",
			wantCmd: nil,
			wantErr: true,
			errMsg:  "unknown command: test",
		},
		{
			name:    "get command with empty macro",
			macro:   &Repo{macro: map[string]*command.Templates{}},
			cmdName: "",
			wantCmd: nil,
			wantErr: true,
			errMsg:  "unknown command: ",
		},
		{
			name:    "get command with non-empty macro",
			macro:   &Repo{macro: map[string]*command.Templates{"test": nil}},
			cmdName: "",
			wantCmd: nil,
			wantErr: true,
			errMsg:  "unknown command: ",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, err := tt.macro.Get(tt.cmdName, "")
			if (err != nil) != tt.wantErr {
				t.Errorf("Repo.Get() error = %v, wantErr %v", err, tt.wantErr)
			}

			if err != nil && err.Error() != tt.errMsg {
				t.Errorf("Repo.Get() error message = %v, want %v", err.Error(), tt.errMsg)
			}

			if cmd != tt.wantCmd {
				t.Errorf("Repo.Get() cmd = %v, want %v", cmd, tt.wantCmd)
			}
		})
	}
}
func TestLoadFromFile(t *testing.T) {
	macroDir := os.TempDir()
	domain := "example.com"

	// Create temporary test file
	tempFile, err := os.CreateTemp(macroDir, "macro.yaml")
	if err != nil {
		t.Fatalf("Failed to create temporary test file: %v", err)
	}

	// Write test data to the temporary test file
	_, err = tempFile.WriteString(`
version: 1
domains:
  - example.com
macro:
  test:
    - send hello
    - wait 5
`)
	if err != nil {
		t.Fatalf("Failed to write to temporary test file: %v", err)
	}

	// Load macro from temporary test file
	macro, err := LoadFromFile(tempFile.Name())
	if err != nil {
		t.Fatalf("Failed to load macro from temporary test file: %v", err)
	}

	// Check if macro was loaded correctly
	if len(macro.macro) != 1 {
		t.Errorf("LoadFromFile() macro length = %d, want %d", len(macro.macro), 1)
	}

	if len(macro.domains) != 1 {
		t.Errorf("LoadFromFile() domains length = %d, want %d", len(macro.domains), 1)
	}

	if macro.domains[0] != domain {
		t.Errorf("LoadFromFile() domain = %s, want %s", macro.domains[0], domain)
	}

	cmd, err := macro.Get("test", "")
	if err != nil {
		t.Errorf("LoadFromFile() error = %v, want nil", err)
	}

	if cmd == nil {
		t.Errorf("LoadFromFile() cmd = %v, want non-nil", cmd)
	}
}

func TestLoadFromFile_InvalidFile(t *testing.T) {
	macroDir := os.TempDir()

	// Create temporary test file
	tempFile, err := os.CreateTemp(macroDir, "macro.yaml")
	if err != nil {
		t.Fatalf("Failed to create temporary test file: %v", err)
	}

	// Write test data to the temporary test file
	_, err = tempFile.WriteString("Some\n  - invalid\n    data")
	if err != nil {
		t.Fatalf("Failed to write to temporary test file: %v", err)
	}

	// Load macro from temporary test file
	_, err = LoadFromFile(tempFile.Name())
	if err == nil {
		t.Fatalf("LoadFromFile() error = %v, want non-nil", err)
	}
}

func TestLoadFromFile_InvalidVersion(t *testing.T) {
	macroDir := os.TempDir()

	// Create temporary test file
	tempFile, err := os.CreateTemp(macroDir, "macro.yaml")
	if err != nil {
		t.Fatalf("Failed to create temporary test file: %v", err)
	}

	// Write test data to the temporary test file
	_, err = tempFile.WriteString(`
version: 2
domains:
  - example.com
macro:
  test:
    - send hello
    - wait 5
`)
	require.NoError(t, err)

	// Load macro from temporary test file
	_, err = LoadFromFile(tempFile.Name())
	assert.ErrorContains(t, err, "unsupported macro version")
}

func TestLoadFromFile_NotExists(t *testing.T) {
	_, err := LoadFromFile("/tmp/TestLoadFromFile_NotExists.yaml")
	if err == nil {
		t.Fatalf("LoadFromFile() error = %v, want non-nil", err)
	}
}

func TestMacro_GetNames(t *testing.T) {
	tests := []struct {
		name  string
		macro *Repo
		want  []string
	}{
		{
			name: "empty macro",
			macro: &Repo{
				macro: map[string]*command.Templates{},
			},
			want: []string{},
		},
		{
			name: "single command macro",
			macro: &Repo{
				macro: map[string]*command.Templates{
					"test": nil,
				},
			},
			want: []string{"test"},
		},
		{
			name: "multiple command macro",
			macro: &Repo{
				macro: map[string]*command.Templates{
					"command1": nil,
					"command2": nil,
					"command3": nil,
				},
			},
			want: []string{"command1", "command2", "command3"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.macro.GetNames()
			assert.ElementsMatch(t, tt.want, got, "GetNames() = %v, want %v", got, tt.want)
		})
	}
}

func TestMacro_LoadMacroForDomain(t *testing.T) {
	tests := []struct {
		name        string
		setup       func(macroDir string) // setup function to prepare test environment
		domain      string
		expectedErr string
		expectedLen int // expected number of macros loaded
	}{
		{
			name: "no files in directory",
			setup: func(_ string) {
				// No setup needed, empty directory suffices
			},
			domain:      "example.com",
			expectedErr: "",
			expectedLen: 0,
		},
		{
			name: "matching domain in YAML file",
			setup: func(macroDir string) {
				err := os.WriteFile(macroDir+"/macro1.yaml", []byte(`
version: 1
domains:
  - example.com
macro:
  test:
    - send hello
    - wait 5
`), 0o600)

				assert.NoError(t, err)
			},
			domain:      "example.com",
			expectedErr: "",
			expectedLen: 1,
		},
		{
			name: "no matching domain in files",
			setup: func(macroDir string) {
				err := os.WriteFile(macroDir+"/macro1.yaml", []byte(`
version: 1
domains:
  - otherdomain.com
macro:
  test:
    - send hello
    - wait 5
`), 0o600)
				assert.NoError(t, err)
			},
			domain:      "example.com",
			expectedErr: "",
			expectedLen: 0,
		},
		{
			name: "invalid file contents",
			setup: func(macroDir string) {
				err := os.WriteFile(macroDir+"/macro1.yaml", []byte("Invalid YAML content"), 0o600)
				assert.NoError(t, err)
			},
			domain:      "example.com",
			expectedErr: "yaml: unmarshal errors",
			expectedLen: 0,
		},
		{
			name: "multiple files with partially matching domains",
			setup: func(macroDir string) {
				err := os.WriteFile(macroDir+"/macro1.yaml", []byte(`
version: 1
domains:
  - example.com
macro:
  test:
    - send hello
    - wait 5
`), 0o600)
				assert.NoError(t, err)
				err = os.WriteFile(macroDir+"/macro2.yaml", []byte(`
version: 1
domains:
  - anotherdomain.com
macro:
  other:
    - edit world
`), 0o600)
				assert.NoError(t, err)
			},
			domain:      "example.com",
			expectedErr: "",
			expectedLen: 1,
		},
		{
			name: "merge macros successfully",
			setup: func(macroDir string) {
				err := os.WriteFile(macroDir+"/macro1.yaml", []byte(`
version: 1
domains:
  - example.com
macro:
  test1:
    - send hello
`), 0o600)
				assert.NoError(t, err)
				err = os.WriteFile(macroDir+"/macro2.yaml", []byte(`
version: 1
domains:
  - example.com
macro:
  test2:
    - wait 5
`), 0o600)
				assert.NoError(t, err)
			},
			domain:      "example.com",
			expectedErr: "",
			expectedLen: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			macroDir := t.TempDir()

			if tt.setup != nil {
				tt.setup(macroDir)
			}

			got, err := LoadMacroForDomain(macroDir, tt.domain)

			if tt.expectedErr == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tt.expectedErr)
			}

			if tt.expectedLen == 0 {
				assert.Nil(t, got)
			} else {
				assert.NotNil(t, got)
				assert.Equal(t, tt.expectedLen, len(got.macro))
			}
		})
	}
}

func TestMacro_LoadMacroForDomain_HostMatching(t *testing.T) {
	tests := []struct {
		name    string
		domains string
		host    string
		want    bool
	}{
		{name: "same host", domains: "example.com", host: "example.com", want: true},
		{name: "subdomain", domains: "example.com", host: "api.example.com", want: true},
		{name: "nested subdomain", domains: "example.com", host: "v1.api.example.com", want: true},
		{name: "host with the same ending", domains: "example.com", host: "notexample.com"},
		{name: "subdomain of a host with the same ending", domains: "example.com", host: "api.notexample.com"},
		{name: "parent of the domain", domains: "api.example.com", host: "example.com"},
		{name: "leading dot and a subdomain", domains: ".example.com", host: "api.example.com", want: true},
		{name: "leading dot and the domain itself", domains: ".example.com", host: "example.com"},
		{name: "leading dot and a host with the same ending", domains: ".example.com", host: "notexample.com"},
		{name: "second domain of the file", domains: "other.com, example.com", host: "example.com", want: true},
		{name: "capital letters in the host", domains: "example.com", host: "API.Example.COM", want: true},
		{name: "capital letters in the domain", domains: "Example.COM", host: "example.com", want: true},
		{name: "capital letters in a domain with a leading dot", domains: ".Example.COM", host: "api.example.com", want: true},
		{name: "capital letters in a host with the same ending", domains: "example.com", host: "NotExample.com"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			macroDir := t.TempDir()
			content := "version: 1\ndomains: [" + tt.domains + "]\nmacro:\n  test: [exit]\n"
			require.NoError(t, os.WriteFile(macroDir+"/macro.yaml", []byte(content), 0o600))

			got, err := LoadMacroForDomain(macroDir, tt.host)

			require.NoError(t, err)

			if !tt.want {
				assert.Nil(t, got)
				return
			}

			require.NotNil(t, got)
			assert.Equal(t, []string{"test"}, got.GetNames())
		})
	}
}

func TestRepo_FindDuplicate(t *testing.T) {
	// newRepo returns a repo for the domains, separated by spaces, that defines the macros, separated by spaces.
	newRepo := func(t *testing.T, domains, macros string) *Repo {
		t.Helper()

		repo := New(strings.Fields(domains))
		for _, name := range strings.Fields(macros) {
			require.NoError(t, repo.AddCommands(name, []string{"exit"}))
		}

		return repo
	}

	tests := []struct {
		name     string
		domains  string
		other    string
		macros   string
		replaced string // domains of the replaced file, which defines the macro a
		want     string
		wantHost string
	}{
		{name: "same domain", domains: "example.com", other: "example.com", macros: "b", want: "b", wantHost: "example.com"},
		{name: "first name in order", domains: "example.com", other: "example.com", macros: "c b a", want: "a", wantHost: "example.com"},
		{name: "other macro", domains: "example.com", other: "example.com", macros: "d"},
		{name: "subdomain", domains: "api.example.com", other: "example.com", macros: "a", want: "a", wantHost: "api.example.com"},
		{name: "parent domain", domains: "example.com", other: "api.example.com", macros: "a", want: "a", wantHost: "api.example.com"},
		{name: "leading dot", domains: ".example.com", other: "example.com", macros: "a", want: "a", wantHost: "*.example.com"},
		{name: "two leading dots", domains: ".example.com", other: ".example.com", macros: "a", want: "a", wantHost: "*.example.com"},
		{name: "leading dot and a subdomain", domains: "api.example.com", other: ".example.com", macros: "a", want: "a", wantHost: "api.example.com"},
		{name: "one domain of many", domains: "a.com b.com", other: "c.com b.com", macros: "a", want: "a", wantHost: "b.com"},
		{name: "unrelated domain", domains: "example.com", other: "example.org", macros: "a"},
		{name: "domain with the same ending", domains: "example.com", other: "notexample.com", macros: "a"},
		{name: "sibling subdomains", domains: "a.example.com", other: "b.example.com", macros: "a"},
		{name: "duplicate of the replaced file", domains: "example.com", other: "api.example.com", macros: "a", replaced: "example.com"},
		{name: "new macro in the update", domains: "example.com", other: "api.example.com", macros: "a b", replaced: "example.com", want: "b", wantHost: "api.example.com"},
		{name: "wider domain in the update", domains: "example.com", other: "example.com", macros: "a", replaced: "api.example.com", want: "a", wantHost: "example.com"},
		{name: "domain itself in the update", domains: "example.com", other: "example.com", macros: "a", replaced: ".example.com", want: "a", wantHost: "example.com"},
		{name: "domains in different case", domains: "example.com", other: "API.Example.com", macros: "a", want: "a", wantHost: "API.Example.com"},
		{name: "duplicate of the replaced file in different case", domains: "Example.com", other: "example.com", macros: "a", replaced: "EXAMPLE.com"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newRepo(t, tt.domains, "a b c")

			name, host, ok := repo.findDuplicate(newRepo(t, tt.other, tt.macros), newRepo(t, tt.replaced, "a"))

			assert.Equal(t, tt.want, name)
			assert.Equal(t, tt.wantHost, host)
			assert.Equal(t, tt.want != "", ok)
		})
	}
}
