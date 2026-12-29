# gphotos-turbo

High-speed Google Photos uploader CLI & TUI — a fork of [`gphotosuploader/gphotos-uploader-cli`](https://github.com/gphotosuploader/gphotos-uploader-cli) built for large photo and video libraries.

## Preview

![gphotos-turbo uploading dashboard](docs/images/tui-uploading.svg)

![gphotos-turbo scanning dashboard](docs/images/tui-scanning.svg)

## What's Different from Upstream

| Area | Upstream `gphotos-uploader-cli` v6 | `gphotos-turbo` |
|---|---|---|
| Upload concurrency | Single-threaded sequential loop | Configurable worker pool (`-j` / `--concurrency`, default `8`) |
| HTTP round-trips | 4 round-trips per photo (`ResumableUploader`: start → query → upload → batchCreate(1)) | Hybrid uploader: single-request `SimpleUploader` for files ≤ 50 MiB, `ResumableUploader` for large videos |
| Media item creation | 1 item per `batchCreate` call | Batched `CreateManyToAlbum` (`--batch-size`, default `25`, max `50`) |
| `file already closed` log spam | Fires on every upload | Eliminated for normal files |
| Scanning startup | Silent scan | Live scan progress (`checked` / `to upload` / `skipped`) + `SkipDir` for excluded globs (e.g. `.cache/**`) |
| Error retries | Fails & skips immediately | Exponential backoff on HTTP `429` (up to 6 retries) and transient `5xx`/network errors (up to 3 retries) |
| Terminal UI | Plain progress bar | Adaptive Charmbracelet full-screen dashboard (`bubbletea` + `bubbles` + `lipgloss`) with smoothed ETA |

In real-world testing on large libraries, throughput jumped from ~0.16 files/s to ~3–4 files/s (**~20x faster**).

## Build & Install

Requires Go 1.26+.

```bash
git clone https://github.com/t1anz0ng/gphotos-turbo.git
cd gphotos-turbo
go build -o /opt/homebrew/bin/gphotos-turbo .
```

Existing configs, OAuth tokens, and LevelDB upload tracking in `~/.gphotos-uploader-cli/` are reused automatically.

## Initial Setup (Google Cloud OAuth)

Run `gphotos-turbo init` to create a ready-to-edit `~/.gphotos-uploader-cli/config.hjson` template (with sensible image/video/RAW defaults) and print the setup guide:

```bash
gphotos-turbo init
# Or print only the guide without modifying config:
gphotos-turbo init --guide
```

1. **Create a project** at [Google Cloud Console](https://console.cloud.google.com/) and select it.
2. **Enable the Photos Library API** under *APIs & Services → Library*.
3. **Configure Branding** at [Auth Branding](https://console.cloud.google.com/auth/branding): fill in App name, Support email, Homepage URL & Privacy policy URL (e.g. `https://example.com`), and add `example.com` (without `https://`) under *Authorized domains*. Click **Save**.
4. **Publish the app** at [Auth Audience](https://console.cloud.google.com/auth/audience): click **Publish app** and confirm. Personal apps do not require verification review, and publishing avoids 403 test-user errors and 7-day token expiration.
5. **Create OAuth credentials** at [Auth Clients](https://console.cloud.google.com/auth/clients): choose **Desktop app**, then copy the Client ID and Client Secret.
6. **Edit** `~/.gphotos-uploader-cli/config.hjson` and fill in `ClientID`, `ClientSecret`, `Account`, and `SourceFolder`.
7. **Authenticate**: run `gphotos-turbo auth`. When Google displays *"This app isn't verified"*, click **Advanced → Go to app (unsafe)** and grant access.

## Usage

```bash
# Authenticate once with your Google Cloud OAuth credentials
gphotos-turbo auth

# Dry run
gphotos-turbo push --dry-run

# Upload with adaptive Bubble Tea dashboard (default: 8 workers, batch size 25)
gphotos-turbo push

# Tune concurrency / batch size (lower -j if hitting HTTP 429 rate limits)
gphotos-turbo push -j 6 --batch-size 25

# Disable full-screen TUI (for scripts, cron, or debugging)
gphotos-turbo push --no-tui
```

### Push Flags

- `-j, --concurrency int` — Number of concurrent file uploads (default `8`)
- `--batch-size int` — Number of uploaded tokens per `batchCreate` request, `1–50` (default `25`)
- `--dry-run` — Preview matched files without uploading
- `--no-tui` — Disable the full-screen Bubble Tea dashboard (auto-disabled for non-TTY, `--debug`, and `--silent`)

## Resumability & Errors

Only items for which Google Photos returns a created `MediaItem` are recorded in `~/.gphotos-uploader-cli/uploaded_files`. Press `q` or `Ctrl+C` at any time — re-running `gphotos-turbo push` automatically skips completed files and retries failed or newly added ones.

## License

MIT — see [LICENSE](LICENSE).
