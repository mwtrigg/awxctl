// Package cli is the command wiring: it reads flags, calls core and prints. No API
// logic lives here.
package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/mwtrigg/awxctl/internal/config"
	"github.com/mwtrigg/awxctl/internal/core"
	"github.com/mwtrigg/ctlkit/output"
	"github.com/mwtrigg/ctlkit/version"
)

// exitWaiting is awxctl's own exit code (9): the wait ran out and the job is still running.
const exitWaiting = 9

func init() { output.ExtraKinds[exitWaiting] = "still_running" }

var (
	flagOutput   string
	flagContext  string
	flagField    string
	flagInsecure bool
	flagRaw      bool
	flagTimeout  time.Duration
	flagRetries  int
	flagFields   string
	flagTZ       string
)

// zone resolves --tz / AWXCTL_TZ: an IANA name, "local", or empty for UTC as the
// API gives it.
func zone() (*time.Location, error) {
	name := strings.TrimSpace(flagTZ)
	switch strings.ToLower(name) {
	case "", "utc":
		return nil, nil
	case "local":
		return time.Local, nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, &usageError{"--tz " + name + ": not a time zone name (use one like America/New_York, or local)"}
	}
	return loc, nil
}

var warnedHTTP bool

// loopback reports whether the url points at this machine, where plain http
// leaves nothing on a wire (the demo controller, a local port forward).
func loopback(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// cliErr carries an exit code for an error that was already printed.
type cliErr struct{ code int }

func (e *cliErr) Error() string { return "" }

// usageError marks a bad flag or argument (exit code 5).
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

var rootCmd = &cobra.Command{
	Use:   "awxctl",
	Short: "awxctl: AWX and Ansible Automation Platform CLI for agents and operators",
	Long: `awxctl is a CLI for the AWX / Ansible Automation Platform controller API.

Single static binary. Machine-readable output. Structured errors.
Settings: flags override AWXCTL_* environment variables, which override
~/.config/awxctl/config.yaml.`,
	SilenceUsage:  true,
	SilenceErrors: true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if flagYes {
			flagApply = true
		}
		if err := enforceMCPPolicy(cmd, args); err != nil {
			return err
		}
		output.Raw = flagRaw
		output.Field = flagField
		output.Limit, output.Fetched, output.Total, output.TotalKnown = 0, 0, 0, false
		output.Notes = nil
		output.Record = false
		output.Summary = nil
		output.Fields = nil
		for _, f := range strings.Split(flagFields, ",") {
			if f = strings.TrimSpace(f); f != "" {
				output.Fields = append(output.Fields, f)
			}
		}
		loc, err := zone()
		if err != nil {
			return err
		}
		output.Zone = loc
		output.Command = strings.TrimPrefix(cmd.CommandPath(), "awxctl ")
		if !cmd.Flags().Changed("output") {
			def, err := defaultOutput()
			if err != nil {
				return err
			}
			flagOutput = def
		}
		if flagYes {
			flagApply = true
		}
		if flagApply && flagDryRun {
			fmt.Fprintln(os.Stderr, "note: --dry-run wins over --apply: nothing will be changed")
		}

		switch output.Format(flagOutput) {
		case output.FormatJSON, output.FormatJSONL, output.FormatTable, output.FormatCSV:
		default:
			bad := flagOutput
			flagOutput = string(output.DefaultFormat()) // so the error itself is structured
			return &usageError{"unknown output format " + bad + ": use json, jsonl, table or csv"}
		}
		return nil
	},
}

// classify maps an error to an exit code.
func classify(err error) int {
	var ue *usageError
	var fe *output.FieldError
	var pe *config.PermissionError
	var uo *core.OutcomeUnknownError
	var amb *core.AmbiguousError
	switch {
	case errors.Is(err, core.ErrWaitTimeout):
		return exitWaiting
	case errors.As(err, &uo):
		return output.ExitUnknown
	case errors.Is(err, context.Canceled):
		return output.ExitError // interrupted before anything (more) was sent
	case errors.As(err, &pe), errors.Is(err, core.ErrDenied):
		return output.ExitPermission
	case errors.Is(err, config.ErrNotConfigured), errors.As(err, &ue), errors.As(err, &fe), isCobraUsage(err),
		errors.Is(err, core.ErrUsage), errors.As(err, &amb):
		return output.ExitUsage
	case errors.Is(err, core.ErrNotFound):
		return output.ExitNotFound
	case errors.Is(err, core.ErrConnect):
		return output.ExitConnect
	case errors.Is(err, core.ErrAuth):
		return output.ExitAuthError
	}
	return output.ExitError
}

// isCobraUsage recognises cobra's own flag, argument and command errors.
func isCobraUsage(err error) bool {
	m := err.Error()
	for _, p := range []string{"unknown command", "unknown flag", "unknown shorthand flag", "accepts ", "requires at least", "required flag", "invalid argument", "flag needs an argument"} {
		if strings.HasPrefix(m, p) {
			return true
		}
	}
	return false
}

// Execute runs the root command and returns the exit code.
func Execute() int {
	// Ctrl-C and a kill from a supervisor (the MCP server's time limit) cancel the
	// context: the request in flight is recorded as outcome unknown, later steps
	// as skipped, and the audit record is written before the process ends.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := rootCmd.ExecuteContext(ctx); err != nil {
		var ce *cliErr
		if errors.As(err, &ce) {
			return ce.code
		}
		code := classify(err)
		output.PrintError(errorFormat(), err.Error(), code)
		return code
	}
	return output.ExitSuccess
}

// connect loads the active context and builds a client for it.
func connect() (*config.Context, string, *core.Client, error) {
	name, err := config.ActiveContextName(flagContext)
	if err != nil {
		return nil, "", nil, err
	}
	_, ctx, err := config.LoadConfig(flagContext)
	if err != nil {
		return nil, "", nil, err
	}
	if err := ctx.ValidateMode(); err != nil {
		return nil, "", nil, &usageError{err.Error()}
	}
	if strings.HasPrefix(strings.ToLower(ctx.URL), "http://") && !warnedHTTP && !loopback(ctx.URL) {
		warnedHTTP = true
		fmt.Fprintln(os.Stderr, "warning: the url is http://, so the token and everything else travel unencrypted")
	}
	if flagInsecure {
		off := false
		ctx.TLSVerify = &off
	}
	client, err := core.NewClient(ctx, core.Options{Timeout: flagTimeout, Retries: flagRetries})
	if err != nil {
		return nil, "", nil, &usageError{err.Error()}
	}
	return ctx, name, client, nil
}

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print version information",
	Args:  cobra.NoArgs,
	RunE: func(*cobra.Command, []string) error {
		cols := []output.Column{{Key: "version", Header: "VERSION"}, {Key: "os", Header: "OS"}, {Key: "arch", Header: "ARCH"}}
		row := map[string]any{"version": version.Version, "os": runtime.GOOS, "arch": runtime.GOARCH}
		return output.Print(output.Format(flagOutput), cols, []map[string]any{row})
	},
}

func init() {
	pf := rootCmd.PersistentFlags()
	pf.StringVarP(&flagOutput, "output", "o", string(output.DefaultFormat()), "output format: json|jsonl|table|csv (default: AWXCTL_OUTPUT, then the context's output setting, then json)")
	pf.StringVarP(&flagContext, "context", "c", "", "override current context")
	pf.StringVar(&flagField, "field", "", "print only this field of each result, one value per line")
	pf.StringVar(&flagFields, "fields", "", "keep only these fields of each result, comma-separated, e.g. id,name,status (all formats)")
	pf.StringVar(&flagTZ, "tz", os.Getenv("AWXCTL_TZ"), "show times in this zone: an IANA name like America/New_York, or local (default UTC; also the zone of --since/--until given without one)")
	pf.DurationVar(&flagTimeout, "timeout", 180*time.Second, "timeout of each API request")
	pf.IntVar(&flagRetries, "retries", 2, "retries of read-only calls after a connection error or 502/503/504 (writes are never retried)")
	pf.BoolVar(&flagRaw, "raw", false, "include raw API values (*_raw, *_unix) next to the readable ones")
	pf.BoolVar(&flagInsecure, "insecure", false, "disable TLS verification")

	rootCmd.AddCommand(authCmd)
	rootCmd.AddCommand(versionCmd)
}

// cliPrintErr prints a structured error and returns the exit code to end with.
func cliPrintErr(outFmt output.Format, msg string, code int) error {
	output.PrintError(outFmt, msg, code)
	return &cliErr{code: code}
}

// defaultOutput resolves the output format when --output was not given: the
// AWXCTL_OUTPUT environment variable, then the active context's output setting,
// then json. A person can set table for their own terminal; agents and scripts
// that want JSON pass -o json or leave the variable unset.
func defaultOutput() (string, error) {
	if v := strings.TrimSpace(os.Getenv("AWXCTL_OUTPUT")); v != "" {
		if !validOutput(v) {
			return "", &usageError{msg: "AWXCTL_OUTPUT: unknown output format " + v + ": use json, jsonl, table or csv"}
		}
		return v, nil
	}
	// The config is read leniently here: a broken or missing config is reported by
	// the command itself, in whatever format is the default.
	if cfg, err := config.LoadConfigFile(); err == nil {
		if name, err := config.ActiveContextName(flagContext); err == nil && name != "" {
			if v := strings.TrimSpace(cfg.Contexts[name].Output); v != "" {
				if !validOutput(v) {
					return "", &usageError{msg: "context " + name + ": unknown output format " + v + ": use json, jsonl, table or csv"}
				}
				return v, nil
			}
		}
	}
	return string(output.DefaultFormat()), nil
}

func validOutput(v string) bool {
	switch output.Format(v) {
	case output.FormatJSON, output.FormatJSONL, output.FormatTable, output.FormatCSV:
		return true
	}
	return false
}

// errorFormat is the format an error is printed in when the command never got as
// far as resolving the default (a bad flag, an unknown command).
func errorFormat() output.Format {
	if !rootCmd.PersistentFlags().Changed("output") {
		if v := strings.TrimSpace(os.Getenv("AWXCTL_OUTPUT")); validOutput(v) {
			return output.Format(v)
		}
	}
	if validOutput(flagOutput) {
		return output.Format(flagOutput)
	}
	return output.DefaultFormat()
}
