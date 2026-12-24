package cli

import (
	"github.com/mwtrigg/ctlkit/output"
	"github.com/mwtrigg/ctlkit/selfupdate"
)

func init() {
	rootCmd.AddCommand(selfupdate.New(selfupdate.Config{
		Tool:   "awxctl",
		Repo:   "mwtrigg/awxctl",
		Keys:   releaseKeys,
		Format: func() output.Format { return output.Format(flagOutput) },
		DryRun: func() bool { return flagDryRun },
		Fail:   cliPrintErr,
	}).Command())
}
