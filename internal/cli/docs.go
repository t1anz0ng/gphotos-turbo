package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

const fullDocsMarkdown = `# gphotos-turbo — Complete CLI & Agent Reference

High-speed Google Photos uploader CLI & TUI (fork of gphotos-uploader-cli).
Designed for large media libraries with concurrent uploads, batched media item
creation, streaming scan-while-upload, automatic retries, and a Charmbracelet
Bubble Tea dashboard.

## Quick Start

1. Initialize config template and view the OAuth setup guide:
   gphotos-turbo init
   # Or print only the setup guide without modifying existing config:
   gphotos-turbo init --guide

2. Edit ~/.gphotos-uploader-cli/config.hjson with your OAuth ClientID,
   ClientSecret, Gmail Account, and absolute SourceFolder path.

3. Authenticate once (opens browser for Google OAuth consent):
   gphotos-turbo auth

4. Preview matched files without uploading:
   gphotos-turbo push --dry-run

5. Upload (resumable; safe to stop with q or Ctrl+C at any time):
   gphotos-turbo push

## Commands & Flags

Global flags (available on all commands):
- --config string   Config & database directory (default "~/.gphotos-uploader-cli")
- --debug           Verbose debug logging (automatically disables full-screen TUI)
- --silent          Suppress non-panic output (automatically disables full-screen TUI)

Commands:
- gphotos-turbo init [--force] [--guide]
    Creates ~/.gphotos-uploader-cli/config.hjson with sensible defaults
    (SecretsBackendType: "auto", common image/RAW/video IncludePatterns,
    and ExcludePatterns for .cache/**, *.xmp, *.aae, .DS_Store).
    Use --guide to print the Google Cloud OAuth setup guide without touching files.
    Use --force to overwrite an existing config directory (deletes tracking DB).

- gphotos-turbo auth [--local-bind-address 127.0.0.1] [--port 0] [--redirect-url URL]
    Runs local OAuth 2.0 loopback flow and stores the token in the configured
    secrets backend (macOS Keychain when SecretsBackendType is "auto").

- gphotos-turbo push [-j N] [--batch-size N] [--dry-run] [--no-tui]
    Scans local folders (showing checked / to upload / skipped counts), uploads
    eligible files concurrently, and commits upload tokens in batches via
    MediaItems.CreateManyToAlbum.
    - -j, --concurrency int   Concurrent file upload workers (default 8)
    - --batch-size int        Tokens per batchCreate call, 1-50 (default 25)
    - --dry-run               Scan and count eligible files without uploading
    - --no-tui                Disable the Bubble Tea full-screen dashboard
                              (auto-disabled for non-TTY stdout, --debug, --silent)

- gphotos-turbo list albums
    Lists albums visible to this OAuth app.

- gphotos-turbo list media-items
    Lists media items uploaded by this OAuth app.

- gphotos-turbo reset filetracker
    Resets the local uploaded_files tracking database.

- gphotos-turbo docs
    Prints this complete Markdown reference to stdout (agent-friendly).

- gphotos-turbo version
    Prints the CLI version.

## Configuration Schema (~/.gphotos-uploader-cli/config.hjson)

Format: HJSON (comments allowed). File permissions should be 0600.

{
  APIAppCredentials: {
    ClientID: "YOUR_APP_CLIENT_ID.apps.googleusercontent.com"
    ClientSecret: "YOUR_APP_CLIENT_SECRET"
  }
  Account: "you@gmail.com"
  // "auto" (OS keyring/Keychain, recommended), "keychain", "secret-service",
  // "kwallet", or "file" (encrypted file; requires GPHOTOS_CLI_TOKENSTORE_KEY).
  SecretsBackendType: "auto"
  Jobs: [
    {
      SourceFolder: "/absolute/path/to/media"
      DeleteAfterUpload: false

      // Omit Album to upload to main library.
      // Static album: "name:My Album"
      // Template album: "template:%_directory%"
      // Album: "template:%_directory%"

      IncludePatterns: [
        "**/*.heic", "**/*.HEIC"
        "**/*.jpeg", "**/*.JPEG"
        "**/*.jpg",  "**/*.JPG"
        "**/*.png",  "**/*.PNG"
        "**/*.gif",  "**/*.GIF"
        "**/*.webp", "**/*.WEBP"
        "**/*.avif", "**/*.AVIF"
        "**/*.raf",  "**/*.RAF"
        "**/*.dng",  "**/*.DNG"
        "**/*.mov",  "**/*.MOV"
        "**/*.mp4",  "**/*.MP4"
        "**/*.avi",  "**/*.AVI"
        "**/*.m4v",  "**/*.M4V"
      ]

      ExcludePatterns: [
        ".cache/**"
        "**/*.xmp", "**/*.XMP"
        "**/*.aae", "**/*.AAE"
        "**/.DS_Store"
      ]
    }
  ]
}

Note: ExcludePatterns with "dir/**" also trigger filepath.SkipDir so large
excluded directories (caches, previews, metadata folders) are skipped immediately.

## Google Cloud OAuth Setup

1. Create a project at https://console.cloud.google.com/ and select it.
2. Enable "Photos Library API" under APIs & Services -> Library.
3. Open https://console.cloud.google.com/auth/branding:
   - Set App name, Support email, Homepage URL (e.g. https://example.com),
     and Privacy policy URL (e.g. https://example.com).
   - Under Authorized domains, add "example.com" (NO http:// or https:// prefix).
   - Save.
4. Open https://console.cloud.google.com/auth/audience:
   - Click "Publish app" and confirm.
   - Personal self-use apps do not need verification review; publishing avoids
     403 test-user eligibility errors and 7-day token expiration.
5. Open https://console.cloud.google.com/auth/clients:
   - Create Client -> Application type: "Desktop app".
   - Copy Client ID and Client Secret into config.hjson.
6. Run "gphotos-turbo auth". On "This app isn't verified", click
   Advanced -> Go to <app> (unsafe) and allow access.

## Environment Variables

- GPHOTOS_CLI_TOKENSTORE_KEY
    Passphrase for the encrypted token store (used when SecretsBackendType is
    "file" or to unlock the macOS keychain non-interactively).

## Behavior & Caveats

- Performance:
  - Files <= 50 MiB use SimpleUploader (single HTTP round-trip, no double-close).
  - Files > 50 MiB fall back to ResumableUploader.
  - Upload tokens are committed in batches via CreateManyToAlbum (default 25).
- Retries & Rate Limits:
  - HTTP 429 ("Upload requests per minute per user"): exponential backoff
    5s -> 10s -> 20s -> 40s -> 60s (up to 6 retries).
  - Transient errors (HTTP 500/502/503/504, EOF, connection reset, broken pipe,
    timeout): exponential backoff up to 3 retries.
  - ErrDailyQuotaExceeded: cancels workers immediately and exits non-zero.
  - Lower concurrency (e.g. -j 4 or -j 6) if hitting frequent HTTP 429 errors.
- Resumability:
  - Only items where Google Photos returns a created MediaItem are written to
    ~/.gphotos-uploader-cli/uploaded_files (LevelDB).
  - Only one gphotos-turbo process can hold the LevelDB lock at a time
    ("resource temporarily unavailable" means another instance is running).
- Google Photos API Scope Limitation (2025+):
  - Third-party API apps can only list/read media they uploaded themselves.
    Use gphotos-turbo as a one-way backup uploader, not a two-way cloud sync.
- Non-TTY / Agent Usage:
  - Pass --no-tui (or run without a TTY) for clean, non-alt-screen output.
  - Run "gphotos-turbo push --dry-run --no-tui" to verify matched file counts.
- Viewing Recently Uploaded Photos:
  - Google Photos sorts the main timeline by EXIF capture date, not upload time.
  - View newly uploaded items at https://photos.google.com/search/_tra_.
`

// NewDocsCmd returns the `docs` command printing full agent-friendly Markdown docs.
func NewDocsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "docs",
		Short: "Print full Markdown documentation (agent-friendly)",
		Long:  `Print complete CLI, config schema, OAuth setup, and troubleshooting documentation as plain Markdown.`,
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Print(fullDocsMarkdown)
		},
	}
}
