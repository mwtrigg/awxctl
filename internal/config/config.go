// Adapted from zbxctl (github.com/mwtrigg/zbxctl, internal/config): port fixes both ways.

package config

import (
	"os"

	kit "github.com/mwtrigg/ctlkit/config"
)

// Context is one named connection: the settings every ctl tool has, and awxctl's own.
type Context struct {
	kit.Context `yaml:",inline"`
	kit.Basic   `yaml:",inline"`
	// AllowedTemplates is the allowlist for launching: job or workflow template names
	// or "id:<n>". Empty means any template the token can launch; the MCP server only
	// ever launches allowlisted templates.
	AllowedTemplates []string `yaml:"allowed_templates"`
	// Flavor is "awx" (API under /api/v2), "aap" (AAP 2.5+ gateway, controller API
	// under /api/controller/v2) or empty/"auto" to detect it from the server.
	Flavor string `yaml:"flavor"`
	// BeforeState controls the before-state file that bulk writes save under
	// --apply. nil means the default, which is on. StateDir is where they go
	// (default ~/.local/state/awxctl).
	// APIVersion pins the controller version this context expects, e.g. "24.6" or
	// "4.6". Empty means detect it from the server.
	APIVersion string `yaml:"api_version"`
}

// The config file, its contexts and the permission tiers are the shared core's.
type Config = kit.File[Context]

type PermissionError = kit.PermissionError

var ErrNotConfigured = kit.ErrNotConfigured

const DefaultStateKeep = kit.DefaultStateKeep

var ValidateTier = kit.ValidateTier

var tool = kit.Tool[Context]{
	Name:    "awxctl",
	Shared:  func(c *Context) *kit.Context { return &c.Context },
	Secrets: []kit.Secret[Context]{{Env: "PASSWORD", Field: func(c *Context) *string { return &c.Password }}},
	Env: func(c *Context) {
		if v := os.Getenv("AWXCTL_USERNAME"); v != "" {
			c.Username = v
		}
		if v := os.Getenv("AWXCTL_FLAVOR"); v != "" {
			c.Flavor = v
		}
		if v := os.Getenv("AWXCTL_API_VERSION"); v != "" {
			c.APIVersion = v
		}
	},
}

// CheckPermission returns an error if the context's tier does not permit required.
func (c *Context) CheckPermission(required string) error { return tool.Check(c, required) }

// LoadConfig reads the file, resolves the active context and applies the environment.
func LoadConfig(override string) (*Config, *Context, error) { return tool.Load(override) }

// LoadConfigFile reads the file without requiring a usable context.
func LoadConfigFile() (*Config, error) { return tool.LoadFile() }

// ActiveContextName is the context a command would use.
func ActiveContextName(override string) (string, error) { return tool.ActiveContextName(override) }

// WriteCurrentContext saves current_context, leaving the rest of the file alone.
func WriteCurrentContext(name string) error { return tool.WriteCurrentContext(name) }

// Path is where the config file is looked for.
func Path() (string, error) { return tool.Path() }
