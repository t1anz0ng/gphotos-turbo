package cli

import (
	"fmt"

	"github.com/mgutz/ansi"
	"github.com/spf13/cobra"

	"github.com/gphotosuploader/gphotos-uploader-cli/internal/app"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/cli/flags"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/log"
)

// InitCmd holds the required data for the init cmd
type InitCmd struct {
	*flags.GlobalFlags

	// command flags
	Force bool
	Guide bool
}

func NewInitCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &InitCmd{GlobalFlags: globalFlags}

	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Initialize the configuration and print setup guide",
		Long:  `Initialize a new configuration template with sensible defaults and print the Google Cloud OAuth setup guide.`,
		Args:  cobra.NoArgs,
		RunE:  cmd.Run,
	}

	initCmd.Flags().BoolVar(&cmd.Force, "force", false, "Overwrite existing configuration")
	initCmd.Flags().BoolVar(&cmd.Guide, "guide", false, "Print the Google Cloud OAuth setup guide without modifying config")

	return initCmd
}

func (cmd *InitCmd) Run(cobraCmd *cobra.Command, args []string) error {
	if cmd.Guide {
		printSetupGuide(cmd.CfgDir + "/" + app.DefaultConfigFilename)
		return nil
	}

	cli, err := app.StartWithoutConfig(Os, cmd.CfgDir)
	if err != nil {
		return err
	}

	if exist := cli.AppDataDirExists(); exist && !cmd.Force {
		log.Infof("Application data already exists. Use `%s` flag to proceed. %s",
			ansi.Color("--force", "white+b"),
			ansi.Color("ALL THE APPLICATION DATA WILL BE DELETED!", "white+b"))
		return fmt.Errorf("application data already exists at %s", cmd.CfgDir)
	}

	filename, err := cli.CreateAppDataDir()
	if err != nil {
		log.Failf("Unable to create application data dir, err: %s", err)
		return err
	}

	log.Done("Configuration template created successfully.")
	printSetupGuide(filename)

	return nil
}

func printSetupGuide(configPath string) {
	bold := func(s string) string { return ansi.Color(s, "white+b") }
	cyan := func(s string) string { return ansi.Color(s, "cyan+b") }

	fmt.Printf(`
%s
%s

  %s  Create a Google Cloud project
      Open https://console.cloud.google.com/ and create a new project
      (e.g. "gphotos-turbo"), then select it.

  %s  Enable the Photos Library API
      Go to APIs & Services → Library, search for "Photos Library API",
      and click Enable.

  %s  Configure OAuth Branding
      Open https://console.cloud.google.com/auth/branding
      Fill in App name, Support email, Homepage URL (e.g. https://example.com),
      Privacy policy URL (e.g. https://example.com), and add "example.com"
      (without https://) under Authorized domains. Click Save.

  %s  Publish the app (avoids 403 test-user errors & 7-day token expiry)
      Open https://console.cloud.google.com/auth/audience
      Click "Publish app" and confirm. Personal apps do not require review.

  %s  Create a Desktop OAuth client
      Open https://console.cloud.google.com/auth/clients
      Click "Create Client" → Application type: "Desktop app".
      Copy the generated Client ID and Client Secret.

  %s  Edit your config file
      %s
      Replace:
        • YOUR_APP_CLIENT_ID
        • YOUR_APP_CLIENT_SECRET
        • YOUR_GOOGLE_PHOTOS_ACCOUNT (your Gmail address)
        • YOUR_FOLDER_PATH (absolute path to your media folder)

  %s  Authenticate & start uploading
      $ %s
      (When Google shows "This app isn't verified", click Advanced → Go to app.)
      $ %s
      $ %s

%s
`,
		bold("Google Photos OAuth Setup Guide"),
		"────────────────────────────────",
		bold("1."),
		bold("2."),
		bold("3."),
		bold("4."),
		bold("5."),
		bold("6."), cyan(configPath),
		bold("7."),
		cyan("gphotos-turbo auth"),
		cyan("gphotos-turbo push --dry-run"),
		cyan("gphotos-turbo push"),
		"Tip: Run `gphotos-turbo init --guide` anytime to view these steps again.",
	)
}
