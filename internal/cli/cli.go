package cli

import (
	"fmt"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/cli/auth"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/cli/flags"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/cli/list"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/cli/push"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/cli/reset"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/cli/version"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/log"
	"github.com/mgutz/ansi"
	"github.com/sirupsen/logrus"
	"github.com/spf13/afero"
	"github.com/spf13/cobra"
)

var (
	longCommandDescription = `
gphotos-turbo — High-speed Google Photos uploader CLI & TUI

Fork of gphotos-uploader-cli with concurrent uploads, batchCreate commits,
single-round-trip simple uploads, automatic HTTP 429 & transient error retries,
and a full-screen Charmbracelet (Bubble Tea + Lipgloss) dashboard.

To get started, initialize your settings by running:
$ gphotos-turbo init

Once configured, upload your folders with:
$ gphotos-turbo push

Or list your albums in Google Photos with:
$ gphotos-turbo list albums

For full documentation (agent-friendly Markdown):
$ gphotos-turbo docs

Fork repository: https://github.com/t1anz0ng/gphotos-turbo
`
	globalFlags *flags.GlobalFlags

	// Os points to the (real) file system.
	// Useful for testing.
	Os = afero.NewOsFs()
)

// NewCommand creates a new gphotosCLI command root
func NewCommand() *cobra.Command {
	// ArduinoCli is the root command
	gphotosCLI := &cobra.Command{
		Use:               "gphotos-turbo",
		Short:             "High-speed Google Photos CLI & TUI.",
		Long:              longCommandDescription,
		PersistentPreRunE: preRun,
	}

	createCliCommandTree(gphotosCLI)

	return gphotosCLI
}

// this is here only for testing
func createCliCommandTree(cmd *cobra.Command) {
	persistentFlags := cmd.PersistentFlags()
	globalFlags = flags.SetGlobalFlags(persistentFlags)

	// Add main commands
	cmd.AddCommand(version.NewCommand())
	cmd.AddCommand(NewInitCmd(globalFlags))
	cmd.AddCommand(push.NewCommand(globalFlags))
	cmd.AddCommand(auth.NewCommand(globalFlags))
	cmd.AddCommand(list.NewCommand(globalFlags))
	cmd.AddCommand(reset.NewCommand(globalFlags))
	cmd.AddCommand(NewDocsCmd())

	// TODO: Set flags here instead of passing globalFlags to all commands.
	// See: https://github.com/arduino/arduino-cli/blob/master/internal/cli/cli.go
	//
	//cmd.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false, "Print the logs on the standard output.")
	//validLogLevels := []string{"trace", "debug", "info", "warn", "error", "fatal", "panic"}
	//cmd.PersistentFlags().String("log-level", "", fmt.Sprintf("Messages with this level and above will be logged. Valid levels are: %s", strings.Join(validLogLevels, ", ")))
	//cmd.RegisterFlagCompletionFunc("log-level", func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	//    return validLogLevels, cobra.ShellCompDirectiveDefault
	//})
	//cmd.PersistentFlags().String("log-file", "", "Path to the file where logs will be written.")
	//validLogFormats := []string{"text", "json"}
	//cmd.PersistentFlags().String("log-format", "", fmt.Sprintf("The output format for the logs, can be: %s", strings.Join(validLogFormats, ", ")))
	//cmd.RegisterFlagCompletionFunc("log-format", func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	//    return validLogFormats, cobra.ShellCompDirectiveDefault
	//})
	//cmd.PersistentFlags().StringVar(&configFile, "config-file", "", "The custom config file (if not specified the default will be used).")
	//cmd.PersistentFlags().Bool("no-color", false, "Disable colored output.")
}

func preRun(cobraCmd *cobra.Command, args []string) error {
	if globalFlags.Silent && globalFlags.Debug {
		return fmt.Errorf("%s and %s cannot be specified at the same time", ansi.Color("--silent", "white+b"), ansi.Color("--debug", "white+b"))
	}
	if globalFlags.Silent {
		log.GetInstance().SetLevel(logrus.FatalLevel)
	}
	if globalFlags.Debug {
		log.GetInstance().SetLevel(logrus.DebugLevel)
	}
	return nil
}
