package push

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"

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
)

// PushCmd holds the required data for the push cmd
type PushCmd struct {
	*flags.GlobalFlags

	// command flags
	DryRunMode  bool
	Concurrency int
	BatchSize   int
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

	return pushCmd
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

	photosService, err := newPhotosService(cli.Client, cli.UploadSessionTracker, cli.Logger)
	if err != nil {
		return err
	}

	return cmd.push(ctx, cli, photosService)
}

// push uploads the files of every configured job using the provided Google Photos client.
func (cmd *PushCmd) push(ctx context.Context, cli *app.App, photosService *gphotos.Client) error {
	if cmd.DryRunMode {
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

		// get UploadItem{} to be uploaded to Google Photos.
		itemsToUpload, err := folder.ScanFolder(cli.Logger)
		if err != nil {
			cli.Logger.Fatalf("Failed to process location '%s': %s", config.SourceFolder, err)
			continue
		}

		totalItems := len(itemsToUpload)
		var uploadedItems int64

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

		cli.Logger.Infof("Found %d items to be uploaded processing location '%s' (concurrency=%d, batch-size=%d).", totalItems, config.SourceFolder, concurrency, batchSize)

		bar := feedback.NewTaskProgressBar("Uploading files...", totalItems, !cmd.Debug)

		itemsGroupedByAlbum := upload.GroupByAlbum(itemsToUpload)
		for albumName, files := range itemsGroupedByAlbum {
			albumId, err := getOrCreateAlbum(ctx, photosService.Albums, albumName)
			if err != nil {
				cli.Logger.Failf("Unable to create album '%s': %s", albumName, err)
				continue
			}

			if cmd.DryRunMode {
				for range files {
					bar.Add(1)
					uploadedItems++
				}
				continue
			}

			type uploadedToken struct {
				file  upload.FileItem
				token string
				err   error
			}

			workCtx, cancel := context.WithCancel(ctx)
			jobs := make(chan upload.FileItem)
			results := make(chan uploadedToken, concurrency*2)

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
							token, err := photosService.Uploader.UploadFile(workCtx, file.Path)
							select {
							case results <- uploadedToken{file: file, token: token, err: err}:
							case <-workCtx.Done():
								return
							}
						}
					}
				}()
			}

			go func() {
				defer close(jobs)
				for _, file := range files {
					select {
					case <-workCtx.Done():
						return
					case jobs <- file:
					}
				}
			}()

			go func() {
				wg.Wait()
				close(results)
			}()

			pending := make([]uploadedToken, 0, batchSize)
			var quotaErr error

			flush := func() {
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

				created, err := photosService.MediaItems.CreateManyToAlbum(workCtx, albumId, batch)
				if err != nil {
					var e *gphotos.ErrDailyQuotaExceeded
					if errors.As(err, &e) {
						cli.Logger.Failf("returning 'quota exceeded' error")
						quotaErr = err
						cancel()
						pending = pending[:0]
						return
					}
					for _, p := range pending {
						cli.Logger.Failf("Error processing %s: %s", p.file, err)
					}
					pending = pending[:0]
					return
				}

				for i, p := range pending {
					var item *media_items.MediaItem
					if i < len(created) {
						item = created[i]
					}
					// The API can reject an item without returning an error, in
					// which case no media item is created. Do not track it as
					// uploaded so a later run retries it.
					if item == nil {
						cli.Logger.Failf("Error processing %s: the API did not create a media item", p.file)
						continue
					}

					if err := cli.FileTracker.MarkAsUploaded(p.file.Path); err != nil {
						cli.Logger.Warnf("Tracking file as uploaded failed: file=%s, error=%v", p.file, err)
					}

					if config.DeleteAfterUpload {
						if err := p.file.Remove(); err != nil {
							cli.Logger.Errorf("Deletion request failed: file=%s, err=%v", p.file, err)
						}
					}

					bar.Add(1)
					atomic.AddInt64(&uploadedItems, 1)
				}
				pending = pending[:0]
			}

			for res := range results {
				if quotaErr != nil {
					break
				}
				if res.err != nil {
					var e *gphotos.ErrDailyQuotaExceeded
					if errors.As(res.err, &e) {
						cli.Logger.Failf("returning 'quota exceeded' error")
						quotaErr = res.err
						cancel()
						break
					}
					cli.Logger.Failf("Error processing %s: %s", res.file, res.err)
					continue
				}

				cli.Logger.Debugf("Uploaded bytes (%d/%d): %s", atomic.LoadInt64(&uploadedItems)+1, totalItems, res.file)
				pending = append(pending, res)
				if len(pending) >= batchSize {
					flush()
				}
			}

			if quotaErr == nil {
				flush()
			}
			cancel()

			if quotaErr != nil {
				bar.Finish()
				return quotaErr
			}
		}

		bar.Finish()

		doneCount := int(uploadedItems)
		cli.Logger.Donef("%d processed files: %d successfully, %d with errors", totalItems, doneCount, totalItems-doneCount)
	}
	return nil
}

func newPhotosService(client *http.Client, sessionTracker app.UploadSessionTracker, logger log.Logger) (*gphotos.Client, error) {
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
