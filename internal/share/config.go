// Package share is multiplayer: other people's coding agents work on this project from their own machines through a
// tool server that runs here, so every read sees the live files and nothing is synced. The host side (Host) serves
// the tools behind one Guard; the guest side (Link) gives a guest's own agent those tools over MCP and carries the
// calls to the host over a WebRTC data channel (relayed by the two pages) or straight over a tailnet.
// See docs/multiplayer.md for the architecture and the threat model.
package share

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// ConfigFile is the host's sharing rules, relative to the project root. Guests can never read or write .drawa/.
const ConfigFile = ".drawa/share.json"

// Role is what a guest with that role may touch. Paths are globs (see Match) relative to the project root.
type Role struct {
	Read      []string `json:"read"`
	Write     []string `json:"write"`
	Commands  []string `json:"commands,omitempty"`  // named commands it may run; nil: every one in Config.Commands
	PerMinute int      `json:"perMinute,omitempty"` // tool calls a minute; 0: DefaultPerMinute
}

// Command is a named command a guest may run: its argv, never free text, in the sandbox (sandbox.go).
type Command struct {
	Argv     []string `json:"argv"`
	Timeout  int      `json:"timeoutSeconds,omitempty"` // 0: 300
	MemoryMB int      `json:"memoryMB,omitempty"`       // 0: 2048
	Write    bool     `json:"write,omitempty"`          // it runs on a copy, and its changes come back (bringBack)
	Outputs  []string `json:"outputs,omitempty"`        // what it may replace although git ignores it ("dist/")
}

type Config struct {
	Roles    map[string]Role    `json:"roles"`
	Deny     []string           `json:"deny"`     // added to BuiltinDeny, never replacing it
	Commands map[string]Command `json:"commands"` // name -> command
	Checks   []string           `json:"checks"`   // command names run on a proposed edit before the host sees it
	Sandbox  struct {
		ReadOnly []string `json:"readOnly"` // extra absolute folders mounted read-only (a toolchain under $HOME)
	} `json:"sandbox"`
}

const (
	DefaultPerMinute = 120
	maxPerMinute     = 6000
	defaultTimeout   = 300
	maxTimeout       = 3600
	defaultMemoryMB  = 2048
)

// BuiltinDeny always wins, for reads and writes, whatever share.json says: secrets (keys, credential files),
// git internals (hooks run code) and Drawa's own folder (including share.json and the audit log).
var BuiltinDeny = []string{
	".env*", "*.env", "*.pem", "*.key", "*.p12", "*.pfx", "*.jks", "*.keystore", "id_rsa*", "id_dsa*", "id_ecdsa*", "id_ed25519*",
	".netrc", "_netrc", ".git-credentials", ".pgpass", ".npmrc", ".pypirc", "credentials.json", ".ssh/", ".aws/", "secrets/", ".git/", ".drawa/",
	"*.tfstate", "*.tfstate.*", "*.tfvars", "*.tfvars.json", ".terraform/", ".kube/", "kubeconfig", ".docker/", ".htpasswd", "*.kdbx", "*.ppk", ".vault-token",
}

// BuiltinWriteDeny are files that make a tool run code on the host later (agent hooks, plugins and MCP servers,
// editor tasks, git hooks and the hook managers that install them, dev containers, direnv): a guest may read them
// but never propose changing them.
var BuiltinWriteDeny = []string{
	".claude/", ".codex/", ".mcp.json", "opencode.json", "opencode.jsonc", ".opencode/", ".gemini/", ".cursor/",
	".githooks/", ".husky/", ".pre-commit-config.yaml", "lefthook.*", ".lefthook.*", "lefthook-local.*", ".lefthook-local.*",
	".overcommit.yml", "simple-git-hooks.*", ".simple-git-hooks.*", "captainhook.json", "grumphp.yml*", ".vscode/", "*.code-workspace", ".idea/", ".zed/", ".nvim.lua", ".nvimrc", ".exrc", ".vimrc", ".gvimrc", ".devcontainer/", ".devcontainer.json",
	".envrc", ".gitmodules", ".gitattributes",
}

// BuiltinAlwaysAsk are files a guest may propose changing, but only the host may approve: they steer every agent on
// the project (CLAUDE.md, AGENTS.md, GEMINI.md, at any depth), run in CI, or run code at install or
// build time. Auto review and Allow everything leave edits to them waiting for the host, and what a writable
// named command does to them stays in its copy (bringBack).
var BuiltinAlwaysAsk = []string{
	"CLAUDE.md", "CLAUDE.local.md", "AGENTS.md", "AGENTS.override.md", "GEMINI.md", ".agents/", ".agent/", ".cursorrules", ".windsurfrules",
	".windsurf/", ".clinerules", ".github/", "package.json", ".pnpmfile.cjs", ".pnpmfile.mjs", "pnpm-workspace.yaml", "package-lock.json",
	"npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb", ".yarn/", ".cargo/", "go.work", ".bundle/",
	"turbo.json", "nx.json", "*.mk", "build.sbt", "mix.exs", "Directory.Build.props", ".npmrc",
	".yarnrc", ".yarnrc.yml", "Makefile", "makefile", "GNUmakefile", "go.mod", "setup.py", "setup.cfg",
	"build.rs", "justfile", "Justfile", "Dockerfile", "docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml",
	".gitlab-ci.yml", ".circleci/", ".buildkite/", ".woodpecker/", ".woodpecker.yml", ".drone.yml", ".travis.yml",
	"Jenkinsfile", "azure-pipelines.yml", "bitbucket-pipelines.yml", "appveyor.yml", ".appveyor.yml",
	"CMakeLists.txt", "meson.build", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts",
	"gradlew", "gradlew.bat", "gradle-wrapper.properties", "pom.xml", "mvnw", "mvnw.cmd", "Rakefile", "Gemfile",
	"composer.json", "Taskfile.*", "tox.ini", "noxfile.py", "Containerfile", "Package.swift",
	"*.lock", "go.sum", "Pipfile", "requirements*.txt", "constraints*.txt", "environment.yml", "*.gradle", "*.gradle.kts",
	"*.gemspec", "Podfile", "*.podspec", "Vagrantfile", "Procfile", "Dockerfile.*", "*.dockerfile", "docker-compose*.yml",
	"docker-compose*.yaml", "compose*.yml", "compose*.yaml", "*.cmake", "*.csproj", "*.targets", "deno.json", "deno.jsonc",
	"*.config.js", "*.config.cjs", "*.config.mjs", "*.config.ts", "*.config.cts", "*.config.mts", "conftest.py", ".*rc", ".*rc.*", "gulpfile.*", "Gruntfile.*", "BUILD.bazel", "WORKSPACE", "WORKSPACE.bazel", "MODULE.bazel", "*.bzl",
	"BUILD", "Tiltfile", "Earthfile", "Snakefile", "Brewfile", "Fastfile", "Dangerfile", "Guardfile", "Capfile",
	"*.gyp", "*.gypi", "configure", "configure.ac", "configure.in", "autogen.sh", "Makefile.*", "SConstruct", "SConscript", "wscript",
	"build.zig", "build.zig.zon", "*.sbt", "buildSrc/", "*.nix", "*.props", "*.fsproj", "*.vbproj", "*.vcxproj", "rebar.config",
	"pytest.ini", "jest.config.json", "angular.json", "project.json", "lerna.json", ".pnp.*", "dodo.py", "fabfile.py", ".justfile",
	"node_modules/", "site-packages/", "*.toml", "vercel.json", "buildspec.yml", "buildspec.yaml", "cloudbuild.yaml", "cloudbuild.yml", ".mvn/", ".goreleaser.yml", ".goreleaser.yaml", "rust-toolchain", ".tool-versions", ".mise/", ".config/",
}

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// DefaultConfig is used while the project has no share.json: readers read everything not denied, editors may also
// propose edits to it, and no command can run.
func DefaultConfig() *Config {
	return &Config{
		Roles: map[string]Role{
			"reader": {Read: []string{"**"}},
			"editor": {Read: []string{"**"}, Write: []string{"**"}},
		},
		Commands: map[string]Command{},
	}
}

// LoadConfig reads root's share.json (none: DefaultConfig). A file that doesn't parse or check is an error: sharing
// doesn't start on rules the host didn't mean.
func LoadConfig(root string) (*Config, error) {
	raw, err := os.ReadFile(filepath.Join(root, ConfigFile))
	if errors.Is(err, os.ErrNotExist) {
		return DefaultConfig(), nil
	}
	if err != nil {
		return nil, err
	}
	cfg := &Config{}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields() // a misspelled "deny" must not silently share a secret
	if err := decoder.Decode(cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	if _, err := decoder.Token(); err != io.EOF { // a brace too many: what comes after it, a "deny" say, wasn't read
		return nil, fmt.Errorf("%s: there's more after the closing brace", ConfigFile)
	}
	if err := cfg.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	return cfg, nil
}

func (cfg *Config) check() error {
	if len(cfg.Roles) == 0 {
		return errors.New("needs at least one role")
	}
	if cfg.Commands == nil {
		cfg.Commands = map[string]Command{}
	}
	for name, role := range cfg.Roles {
		if !nameRe.MatchString(name) {
			return fmt.Errorf("role name %q: use a-z, 0-9, - and _", name)
		}
		if role.PerMinute < 0 || role.PerMinute > maxPerMinute {
			return fmt.Errorf("role %s: perMinute must be 0 to %d", name, maxPerMinute)
		}
		for _, pattern := range append(append([]string{}, role.Read...), role.Write...) {
			if err := checkPattern(pattern); err != nil {
				return fmt.Errorf("role %s: %w", name, err)
			}
		}
		for _, command := range role.Commands {
			if _, ok := cfg.Commands[command]; !ok {
				return fmt.Errorf("role %s: no command named %q", name, command)
			}
		}
	}
	for _, pattern := range cfg.Deny {
		if err := checkPattern(pattern); err != nil {
			return fmt.Errorf("deny: %w", err)
		}
	}
	for name, command := range cfg.Commands {
		if !nameRe.MatchString(name) {
			return fmt.Errorf("command name %q: use a-z, 0-9, - and _", name)
		}
		if len(command.Argv) == 0 || command.Argv[0] == "" {
			return fmt.Errorf("command %s: argv is empty", name)
		}
		if command.Timeout < 0 || command.Timeout > maxTimeout || command.MemoryMB < 0 {
			return fmt.Errorf("command %s: timeoutSeconds must be 0 to %d and memoryMB positive", name, maxTimeout)
		}
	}
	for name, command := range cfg.Commands {
		for _, pattern := range command.Outputs {
			if err := checkPattern(pattern); err != nil {
				return fmt.Errorf("command %s: outputs: %w", name, err)
			}
		}
	}
	for _, check := range cfg.Checks {
		if _, ok := cfg.Commands[check]; !ok {
			return fmt.Errorf("checks: no command named %q", check)
		}
	}
	for _, dir := range cfg.Sandbox.ReadOnly {
		if !filepath.IsAbs(expandHome(dir)) {
			return fmt.Errorf("sandbox.readOnly: %q is not an absolute path", dir)
		}
	}
	return nil
}

// checkPattern refuses a pattern that would match nothing by mistake: one path.Match can't parse (an unclosed
// "["), an empty segment ("a//b", a lone "/"), or ".." (paths never climb out). A denylist that fails open says nothing.
// oddGlobRe finds a brace that isn't escaped, or a [! set.
var oddGlobRe = regexp.MustCompile(`(^|[^\\])[{}]|\[!`)

func checkPattern(pattern string) error {
	if strings.TrimSpace(pattern) == "" || strings.ContainsRune(pattern, 0) {
		return errors.New("empty path pattern")
	}
	if strings.TrimSpace(pattern) != pattern {
		return fmt.Errorf("pattern %q starts or ends with a space", pattern)
	}
	body := strings.TrimSuffix(strings.TrimPrefix(pattern, "/"), "/") // a leading "/" anchors, a trailing one is a folder
	if body == "" {
		return fmt.Errorf("pattern %q names no path", pattern)
	}
	if odd := oddGlobRe.FindString(strings.ReplaceAll(body, `\\`, "")); odd != "" { // they'd be ordinary characters, and match nothing
		return fmt.Errorf("pattern %q: %s isn't supported: write one pattern per name, [^...] for \"not\", or \\{ for a brace in a name", pattern, odd[len(odd)-1:])
	}
	for _, part := range strings.Split(body, "/") {
		switch {
		case part == "":
			return fmt.Errorf("pattern %q has an empty segment", pattern)
		case part == ".": // no path has one, so it would match nothing
			return fmt.Errorf("pattern %q has a . segment: leave it out", pattern)
		case part == "..":
			return fmt.Errorf("pattern %q climbs out with ..", pattern)
		}
		if _, err := path.Match(part, ""); err != nil {
			return fmt.Errorf("pattern %q: %q isn't a valid glob (an unclosed [ ?)", pattern, part)
		}
	}
	return nil
}

func (cfg *Config) role(name string) (Role, bool) {
	role, ok := cfg.Roles[name]
	if ok && role.PerMinute == 0 {
		role.PerMinute = DefaultPerMinute
	}
	return role, ok
}

// RoleNames is the roles a host can invite with, sorted.
func (cfg *Config) RoleNames() []string {
	names := make([]string, 0, len(cfg.Roles))
	for name := range cfg.Roles {
		names = append(names, name)
	}
	sortStrings(names)
	return names
}

func (role Role) mayRun(name string) bool {
	if role.Commands == nil {
		return true
	}
	for _, command := range role.Commands {
		if command == name {
			return true
		}
	}
	return false
}

func expandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return p
}
