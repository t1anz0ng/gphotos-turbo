package push

import (
	"context"
	"fmt"
	"io"
	stdlog "log"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	gphotos "github.com/gphotosuploader/google-photos-api-client-go/v3"
	"github.com/gphotosuploader/google-photos-api-client-go/v3/media_items"
	"github.com/gphotosuploader/google-photos-api-client-go/v3/uploader"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/app"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/cli/flags"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/feedback"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/filter"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/log"
	"github.com/gphotosuploader/gphotos-uploader-cli/internal/upload"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// PushCmd holds the required data for the push cmd
type PushCmd struct {
	*flags.GlobalFlags

	// command flags
	DryRunMode  bool
	Concurrency int
	BatchSize   int
	NoTUI       bool

	// optional TUI event sender (nil in non-TUI / test mode)
	send func(tea.Msg)
}

func NewCommand(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &PushCmd{GlobalFlags: globalFlags}

	pushCmd := &cobra.Command{
		Use:   "push",
		Short: "Upload local folders to Google Photos",
		Long:  `Scan configured folders in the configuration and upload all new object to Google Photos.`,
		Args:  cobra.NoArgs,
		RunE:  cmd.Run,
	}

	pushCmd.Flags().BoolVar(&cmd.DryRunMode, "dry-run", false, "Dry run mode")
	pushCmd.Flags().IntVarP(&cmd.Concurrency, "concurrency", "j", 8, "Number of concurrent file uploads")
	pushCmd.Flags().IntVar(&cmd.BatchSize, "batch-size", 25, "Number of uploaded tokens per batchCreate request (1-50)")
	pushCmd.Flags().BoolVar(&cmd.NoTUI, "no-tui", false, "Disable the full-screen Bubble Tea TUI dashboard")

	return pushCmd
}

func (cmd *PushCmd) emit(msg tea.Msg) {
	if cmd.send != nil {
		cmd.send(msg)
	}
}

func (cmd *PushCmd) Run(cobraCmd *cobra.Command, args []string) error {
	ctx := context.Background()
	cli, err := app.Start(ctx, cmd.CfgDir)
	if err != nil {
		return err
	}
	defer func() {
		_ = cli.Stop()
	}()

	useTUI := !cmd.NoTUI && !cmd.Debug && !cmd.Silent && term.IsTerminal(int(os.Stdout.Fd()))

	var retryCB RetryCallback
	var prog *tea.Program
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if useTUI {
		// Prevent upstream libraries (e.g. google-photos-api-client-go's stdlib
		// log.Printf "file already closed" messages) and logrus from writing
		// directly to stdout/stderr and corrupting the Bubble Tea alt-screen.
		origStdOut := stdlog.Writer()
		stdlog.SetOutput(io.Discard)
		defer stdlog.SetOutput(origStdOut)
		origLogger := cli.Logger
		cli.Logger = &log.DiscardLogger{}
		defer func() { cli.Logger = origLogger }()

		sourceLabel := ""
		if len(cli.Config.Jobs) > 0 {
			sourceLabel = cli.Config.Jobs[0].SourceFolder
		}
		model := newTUIModel(cli.Config.Account, sourceLabel, cmd.Concurrency, cmd.BatchSize, cmd.DryRunMode, cancel)
		prog = tea.NewProgram(model, tea.WithAltScreen())
		cmd.send = prog.Send
		retryCB = func(filePath string, attempt int, wait time.Duration, reason string, err error) {
			cmd.emit(tuiRetryMsg{file: filePath, reason: reason, wait: wait})
		}
	}

	photosService, err := newPhotosService(cli.Client, cli.UploadSessionTracker, cli.Logger, retryCB)
	if err != nil {
		return err
	}

	if !useTUI {
		return cmd.push(workCtx, cli, photosService)
	}

	go func() {
		err := cmd.push(workCtx, cli, photosService)
		prog.Send(tuiDoneMsg{err: err})
	}()

	finalModel, err := prog.Run()
	if err != nil {
		return err
	}
	if fm, ok := finalModel.(tuiModel); ok {
		fmt.Println(fm.summaryLine())
		if fm.cancelled {
			return nil
		}
		return fm.finalErr
	}
	return nil
}

// push uploads the files of every configured job using the provided Google Photos client.
func (cmd *PushCmd) push(ctx context.Context, cli *app.App, photosService *gphotos.Client) error {
	tuiMode := cmd.send != nil
	if cmd.DryRunMode && !tuiMode {
		cli.Logger.Info("[DRY-RUN] Running in dry run mode. No file will be uploaded.")
	}

	// launch all folder upload jobs
	for _, config := range cli.Config.Jobs {
		sourceFolder := config.SourceFolder

		filterFiles, err := filter.Compile(config.IncludePatterns, config.ExcludePatterns)
		if err != nil {
			return err
		}

		folder := upload.UploadFolderJob{
			FileTracker: cli.FileTracker,

			SourceFolder: sourceFolder,
			Album:        config.Album,
			Filter:       filterFiles,
		}

		concurrency := cmd.Concurrency
		if concurrency <= 0 {
			concurrency = 1
		}
		batchSize := cmd.BatchSize
		if batchSize <= 0 {
			batchSize = 1
		}
		if batchSize > 50 {
			batchSize = 50
		}

		var uploadedItems int64
		var totalItems int64
		var bar *feedback.Progress

		if tuiMode {
			cmd.emit(tuiPhaseMsg{phase: "scanning", folder: sourceFolder})
		}

		// Scan first (without competing disk/DB I/O from uploads) so we know
		// the exact queue size, skipped count, and can show an accurate ETA.
		var itemsToUpload []upload.FileItem
		var scanStats upload.ScanStats
		if tuiMode {
			itemsToUpload, scanStats, err = folder.ScanFolderWithProgress(cli.Logger, func(s upload.ScanStats) {
				cmd.emit(tuiScanProgressMsg{scanned: s.Checked, queued: s.Queued, skipped: s.Skipped})
			}, false)
		} else {
			itemsToUpload, scanStats, err = folder.ScanFolderWithProgress(cli.Logger, func(s upload.ScanStats) {
				if s.Checked%500 == 0 {
					fmt.Fprintf(os.Stderr, "\rScanning... %d checked, %d queued, %d skipped", s.Checked, s.Queued, s.Skipped)
				}
			}, true)
		}
		if err != nil {
			if tuiMode {
				cmd.emit(tuiWarnMsg{msg: fmt.Sprintf("Failed to process location '%s': %s", config.SourceFolder, err)})
			} else {
				cli.Logger.Fatalf("Failed to process location '%s': %s", config.SourceFolder, err)
			}
			continue
		}

		totalItems = int64(len(itemsToUpload))
		if tuiMode {
			cmd.emit(tuiScanDoneMsg{total: int(totalItems), skipped: scanStats.Skipped, folder: config.SourceFolder})
		} else {
			cli.Logger.Infof("Scan complete: %d to upload, %d already uploaded skipped (location='%s', concurrency=%d, batch-size=%d).",
				totalItems, scanStats.Skipped, config.SourceFolder, concurrency, batchSize)
			bar = feedback.NewTaskProgressBar("Uploading files...", int(totalItems), !cmd.Debug)
		}

		if cmd.DryRunMode {
			itemsGroupedByAlbum := upload.GroupByAlbum(itemsToUpload)
			for albumName, files := range itemsGroupedByAlbum {
				if _, err := getOrCreateAlbum(ctx, photosService.Albums, albumName); err != nil {
					if tuiMode {
						cmd.emit(tuiErrorMsg{file: albumName, err: fmt.Sprintf("unable to create album: %s", err)})
					} else {
						cli.Logger.Failf("Unable to create album '%s': %s", albumName, err)
					}
					continue
				}
				for _, file := range files {
					if tuiMode {
						cmd.emit(tuiUploadedMsg{count: 1, file: file.Path})
					} else {
						bar.Add(1)
					}
					uploadedItems++
				}
			}

			if bar != nil {
				bar.Finish()
				doneCount := int(uploadedItems)
				cli.Logger.Donef("%d processed files: %d successfully, %d with errors", totalItems, doneCount, int(totalItems)-doneCount)
			}
			continue
		}

		type uploadedToken struct {
			file    upload.FileItem
			albumID string
			size    int64
			token   string
			err     error
		}

		workCtx, cancel := context.WithCancel(ctx)
		jobs := make(chan upload.FileItem, concurrency*4)
		results := make(chan uploadedToken, concurrency*2)

		var albumMu sync.Mutex
		albumCache := make(map[string]string)
		failedAlbums := make(map[string]bool)
		resolveAlbum := func(albumName string) (string, bool) {
			if albumName == "" {
				return "", true
			}
			albumMu.Lock()
			defer albumMu.Unlock()
			if id, ok := albumCache[albumName]; ok {
				return id, true
			}
			if failedAlbums[albumName] {
				return "", false
			}
			id, err := getOrCreateAlbum(workCtx, photosService.Albums, albumName)
			if err != nil {
				failedAlbums[albumName] = true
				if tuiMode {
					cmd.emit(tuiErrorMsg{file: albumName, err: fmt.Sprintf("unable to create album: %s", err)})
				} else {
					cli.Logger.Failf("Unable to create album '%s': %s", albumName, err)
				}
				return "", false
			}
			albumCache[albumName] = id
			return id, true
		}

		var wg sync.WaitGroup
		for w := 0; w < concurrency; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-workCtx.Done():
						return
					case file, ok := <-jobs:
						if !ok {
							return
						}
						albumID, ok := resolveAlbum(file.AlbumName)
						if !ok {
							continue
						}
						fileSize := file.Size()
						token, err := photosService.Uploader.UploadFile(workCtx, file.Path)
						if err != nil {
							var e *gphotos.ErrDailyQuotaExceeded
							if errors.As(err, &e) {
								select {
								case results <- uploadedToken{file: file, albumID: albumID, size: fileSize, token: token, err: err}:
								case <-workCtx.Done():
								}
								cancel()
								return
							}
						}
						select {
						case results <- uploadedToken{file: file, albumID: albumID, size: fileSize, token: token, err: err}:
						case <-workCtx.Done():
							return
						}
					}
				}
			}()
		}

		go func() {
			defer close(jobs)
			for _, item := range itemsToUpload {
				select {
				case <-workCtx.Done():
					return
				case jobs <- item:
				}
			}
		}()

		go func() {
			wg.Wait()
			close(results)
		}()

		pendingByAlbum := make(map[string][]uploadedToken)
		var quotaErr error

		flushAlbum := func(albumID, albumName string) {
			pending := pendingByAlbum[albumID]
			if len(pending) == 0 {
				return
			}
			batch := make([]media_items.SimpleMediaItem, len(pending))
			for i, p := range pending {
				batch[i] = media_items.SimpleMediaItem{
					UploadToken: p.token,
					Filename:    p.file.Path,
				}
			}

			var (
				created []*media_items.MediaItem
				err     error
			)
			backoff := 5 * time.Second
			for attempt := 0; ; attempt++ {
				created, err = photosService.MediaItems.CreateManyToAlbum(workCtx, albumID, batch)
				if err == nil {
					break
				}
				reason, maxRetries, ok := classifyRetryable(err)
				if !ok || attempt >= maxRetries {
					break
				}
				if tuiMode {
					cmd.emit(tuiRetryMsg{file: fmt.Sprintf("batch(%d)", len(pending)), reason: reason, wait: backoff})
				}
				timer := time.NewTimer(backoff)
				select {
				case <-workCtx.Done():
					timer.Stop()
					err = workCtx.Err()
				case <-timer.C:
				}
				if err != nil {
					break
				}
				backoff *= 2
				if backoff > 60*time.Second {
					backoff = 60 * time.Second
				}
			}
			if err != nil {
				var e *gphotos.ErrDailyQuotaExceeded
				if errors.As(err, &e) {
					if !tuiMode {
						cli.Logger.Failf("returning 'quota exceeded' error")
					} else {
						cmd.emit(tuiErrorMsg{file: "quota", err: "daily quota exceeded"})
					}
					quotaErr = err
					cancel()
					pendingByAlbum[albumID] = nil
					return
				}
				for _, p := range pending {
					if tuiMode {
						cmd.emit(tuiErrorMsg{file: p.file.Path, err: err.Error()})
					} else {
						cli.Logger.Failf("Error processing %s: %s", p.file, err)
					}
				}
				pendingByAlbum[albumID] = nil
				return
			}

			committed := 0
			for i, p := range pending {
				var item *media_items.MediaItem
				if i < len(created) {
					item = created[i]
				}
				// The API can reject an item without returning an error, in
				// which case no media item is created. Do not track it as
				// uploaded so a later run retries it.
				if item == nil {
					if tuiMode {
						cmd.emit(tuiErrorMsg{file: p.file.Path, err: "API did not create a media item"})
					} else {
						cli.Logger.Failf("Error processing %s: the API did not create a media item", p.file)
					}
					continue
				}

				if err := cli.FileTracker.MarkAsUploaded(p.file.Path); err != nil {
					if tuiMode {
						cmd.emit(tuiWarnMsg{msg: fmt.Sprintf("Tracking failed for %s: %v", p.file, err)})
					} else {
						cli.Logger.Warnf("Tracking file as uploaded failed: file=%s, error=%v", p.file, err)
					}
				}

				if config.DeleteAfterUpload {
					if err := p.file.Remove(); err != nil {
						if tuiMode {
							cmd.emit(tuiWarnMsg{msg: fmt.Sprintf("Delete failed for %s: %v", p.file, err)})
						} else {
							cli.Logger.Errorf("Deletion request failed: file=%s, err=%v", p.file, err)
						}
					}
				}

				if tuiMode {
					cmd.emit(tuiUploadedMsg{count: 1, bytes: p.size, file: p.file.Path})
				}
				atomic.AddInt64(&uploadedItems, 1)
				committed++
			}
			if tuiMode && committed > 0 {
				cmd.emit(tuiBatchMsg{count: committed, album: albumName, last: pending[len(pending)-1].file.Path})
			}
			pendingByAlbum[albumID] = pendingByAlbum[albumID][:0]
		}

		for res := range results {
			if quotaErr != nil {
				break
			}
			if res.err != nil {
				var e *gphotos.ErrDailyQuotaExceeded
				if errors.As(res.err, &e) {
					if tuiMode {
						cmd.emit(tuiErrorMsg{file: "quota", err: "daily quota exceeded"})
					} else {
						cli.Logger.Failf("returning 'quota exceeded' error")
					}
					quotaErr = res.err
					cancel()
					break
				}
				if errors.Is(res.err, context.Canceled) {
					continue
				}
				if tuiMode {
					cmd.emit(tuiErrorMsg{file: res.file.Path, err: res.err.Error()})
				} else {
					cli.Logger.Failf("Error processing %s: %s", res.file, res.err)
				}
				continue
			}

			if !tuiMode {
				cli.Logger.Debugf("Uploaded bytes (%d): %s", atomic.LoadInt64(&uploadedItems)+1, res.file)
			}
			pendingByAlbum[res.albumID] = append(pendingByAlbum[res.albumID], res)
			if len(pendingByAlbum[res.albumID]) >= batchSize {
				flushAlbum(res.albumID, res.file.AlbumName)
			}
		}

		if quotaErr == nil {
			for albumID, pending := range pendingByAlbum {
				if len(pending) > 0 {
					flushAlbum(albumID, pending[0].file.AlbumName)
				}
			}
		}
		cancel()

		if quotaErr != nil {
			return quotaErr
		}

		if !tuiMode {
			doneCount := int(atomic.LoadInt64(&uploadedItems))
			total := int(atomic.LoadInt64(&totalItems))
			cli.Logger.Donef("%d processed files: %d successfully, %d with errors", total, doneCount, total-doneCount)
		}
	}
	return nil
}

func newPhotosService(client *http.Client, sessionTracker app.UploadSessionTracker, logger log.Logger, retryCB RetryCallback) (*gphotos.Client, error) {
	simple, err := uploader.NewSimpleUploader(client)
	if err != nil {
		return nil, err
	}
	simple.Logger = logger

	resumable, err := uploader.NewResumableUploader(client)
	if err != nil {
		return nil, err
	}
	resumable.Store = sessionTracker
	resumable.Logger = logger

	photos, err := gphotos.NewClient(client)
	if err != nil {
		return nil, err
	}

	// Use SimpleUploader (1 HTTP request, no double-close) for normal files,
	// falling back to ResumableUploader for large videos (>50 MiB).
	photos.Uploader = &hybridUploader{
		simple:    simple,
		resumable: resumable,
		maxSimple: defaultSimpleUploadMaxBytes,
		onRetry:   retryCB,
	}

	return photos, nil
}

// getOrCreateAlbum returns the created (or existent) album in PhotosService.
func getOrCreateAlbum(ctx context.Context, service gphotos.AlbumsService, title string) (string, error) {
	// Returns if empty to avoid a PhotosService call.
	if title == "" {
		return "", nil
	}

	if album, err := service.GetByTitle(ctx, title); err == nil {
		return album.ID, nil
	}

	album, err := service.Create(ctx, title)
	if err != nil {
		return "", err
	}

	return album.ID, nil
}
