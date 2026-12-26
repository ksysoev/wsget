package macro

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/ksysoev/wsget/pkg/core"
	"github.com/ksysoev/wsget/pkg/core/command"
)

type Repo struct {
	macro   map[string]*command.Templates
	domains []string
}

// New creates a new Repo instance with the specified domains.
// The domains parameter is a slice of strings representing the allowed domains for the macro.
// Returns a pointer to the newly created Repo instance.
func New(domains []string) *Repo {
	return &Repo{
		macro:   make(map[string]*command.Templates),
		domains: domains,
	}
}

// AddCommands adds a new macro with the given name and commands to the Repo instance.
// If a macro with the same name already exists, it returns an error.
// If the rawCommands slice is empty, it returns an error.
// If the rawCommands slice has only one command, it adds the command directly to the macro.
// Otherwise, it creates a new Sequence with the commands and adds it to the macro.
func (m *Repo) AddCommands(name string, rawCommands []string) error {
	if _, ok := m.macro[name]; ok {
		return fmt.Errorf("duplicate macro: %s", name)
	}

	if len(rawCommands) == 0 {
		return fmt.Errorf("empty macro: %s", name)
	}

	macro, err := command.NewMacro(rawCommands)
	if err != nil {
		return fmt.Errorf("failed to create macro %q: %w", name, err)
	}

	m.macro[name] = macro

	return nil
}

// merge merges the given macro into the current macro.
// If a macro with the same name already exists, an error is returned.
func (m *Repo) merge(macro *Repo) error {
	for name, cmd := range macro.macro {
		if _, ok := m.macro[name]; ok {
			return fmt.Errorf("duplicate macro %q during merge", name)
		}

		m.macro[name] = cmd
	}

	return nil
}

// matchesHost reports whether one of the macro's domains is the given host or a parent domain of it.
// The domain example.com matches example.com and api.example.com, but not notexample.com.
// A domain with a leading dot, such as .example.com, matches only the subdomains.
// Letter case is ignored, as host names are case-insensitive.
func (m *Repo) matchesHost(host string) bool {
	host = strings.ToLower(host)

	for _, domain := range m.domains {
		domain = strings.ToLower(domain)

		if host == domain || strings.HasSuffix(host, "."+strings.TrimPrefix(domain, ".")) {
			return true
		}
	}

	return false
}

// findDuplicate looks for a macro that both m and other define for the same host.
// It leaves out the duplicates that replaced, the repo that m takes the place of, already has with other for that host.
// It returns the name of the macro and the host, and true if there is one. The host "*.example.com" stands for any subdomain.
func (m *Repo) findDuplicate(other, replaced *Repo) (name, host string, ok bool) {
	names := m.GetNames()
	slices.Sort(names)

	// Domains only narrow down to subdomains, so when a host matches both repos, one of their own domains does too.
	for _, domain := range slices.Concat(m.domains, other.domains) {
		host := domain
		if strings.HasPrefix(domain, ".") {
			host = "*" + domain
		}

		if !m.matchesHost(host) || !other.matchesHost(host) {
			continue
		}

		for _, name := range names {
			if other.macro[name] == nil || (replaced.macro[name] != nil && replaced.matchesHost(host)) {
				continue
			}

			return name, host, true
		}
	}

	return "", "", false
}

// Get returns the Executer associated with the given name, or an error if the name is not found.
func (m *Repo) Get(name, argString string) (core.Executer, error) {
	if cmd, ok := m.macro[name]; ok {
		args := strings.Fields(argString)

		exec, err := cmd.GetExecuter(args)
		if err != nil {
			return nil, fmt.Errorf("failed to get executer for macro %q: %w", name, err)
		}

		return exec, nil
	}

	return nil, fmt.Errorf("unknown command: %s", name)
}

// GetNames returns a list of all macro names stored in the Repo instance.
// It does not take any parameters.
// It returns a slice of strings containing the names of the macros.
func (m *Repo) GetNames() []string {
	names := make([]string, 0, len(m.macro))

	for name := range m.macro {
		names = append(names, name)
	}

	return names
}

// LoadFromFile loads a macro configuration from a file at the given path.
// It returns a Repo instance and an error if the file cannot be read or parsed.
func LoadFromFile(path string) (r *Repo, err error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("fail to open macro file %s: %w", path, err)
	}

	defer func() {
		if e := file.Close(); err == nil && e != nil {
			err = fmt.Errorf("fail to close macro file %s: %w", path, e)
		}
	}()

	cfg, err := newConfig(file)
	if err != nil {
		return nil, fmt.Errorf("fail to load macro from file %s: %w", path, err)
	}

	return cfg.CreateRepo()
}

// isMacroFile reports whether a session loads the given entry of the macro directory:
// it is not a directory and its name ends in .yaml or .yml.
func isMacroFile(entry os.DirEntry) bool {
	return !entry.IsDir() && (strings.HasSuffix(entry.Name(), ".yaml") || strings.HasSuffix(entry.Name(), ".yml"))
}

// LoadMacroForDomain loads and merges macros for a specific domain from YAML files in a given directory.
// It takes macroDir, a string specifying the directory path, and domain, a string specifying the target domain.
// It returns a pointer to a Repo containing merged macros for the domain, or an error in case of failure.
// Errors may occur if the directory cannot be read, files cannot be parsed, or macros fail to merge.
// Ignores non-YAML files, directories, and files without a matching domain.
// A file matches when one of its domains is the target domain or a parent domain of it.
func LoadMacroForDomain(macroDir, domain string) (*Repo, error) {
	files, err := os.ReadDir(macroDir)
	if err != nil {
		return nil, fmt.Errorf("failed to read macro directory %s: %w", macroDir, err)
	}

	var macro *Repo

	for _, file := range files {
		if !isMacroFile(file) {
			continue
		}

		fileMacro, err := LoadFromFile(macroDir + "/" + file.Name())
		if err != nil {
			return nil, fmt.Errorf("failed to load macro from file %q: %w", file.Name(), err)
		}

		if !fileMacro.matchesHost(domain) {
			continue
		}

		if macro == nil {
			macro = fileMacro
		} else {
			err := macro.merge(fileMacro)
			if err != nil {
				return nil, fmt.Errorf("failed to merge macro from file %q: %w", file.Name(), err)
			}
		}
	}

	return macro, nil
}
