package upload

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/facebookgo/symwalk"

	"github.com/gphotosuploader/gphotos-uploader-cli/internal/log"
)

// ScanStats summarizes a folder scan.
type ScanStats struct {
	Checked int
	Queued  int
	Skipped int
}

// ScanFolder return the list of Items{} to be uploaded. It scans the folder and skip
// non allowed files (includePatterns & excludePattens).
func (job *UploadFolderJob) ScanFolder(logger log.Logger) ([]FileItem, error) {
	items, _, err := job.ScanFolderWithProgress(logger, func(s ScanStats) {
		if s.Checked%500 == 0 {
			fmt.Fprintf(os.Stderr, "\rScanning... %d checked, %d queued, %d skipped", s.Checked, s.Queued, s.Skipped)
		}
	}, true)
	return items, err
}

// ScanFolderWithProgress scans the folder and invokes onProgress while walking.
func (job *UploadFolderJob) ScanFolderWithProgress(logger log.Logger, onProgress func(ScanStats), clearLine bool) ([]FileItem, ScanStats, error) {
	var result []FileItem
	var stats ScanStats

	logger.Infof("Scanning folder '%s'...", job.SourceFolder)
	err := symwalk.Walk(job.SourceFolder, job.getItemToUploadFn(&result, &stats, logger, onProgress))
	if clearLine && stats.Checked >= 500 {
		fmt.Fprintf(os.Stderr, "\r\033[K")
	}
	return result, stats, err
}

func (job *UploadFolderJob) getItemToUploadFn(reqs *[]FileItem, stats *ScanStats, logger log.Logger, onProgress func(ScanStats)) filepath.WalkFunc {
	return func(fp string, fi os.FileInfo, errP error) error {
		if fi == nil {
			return nil
		}

		relativePath := RelativePath(job.SourceFolder, fp)

		// If a directory is excluded (including globs like ".dir/**"), skip it!
		if fi.IsDir() {
			if relativePath != "." && (job.Filter.IsExcluded(relativePath) || job.Filter.IsExcluded(relativePath+"/x")) {
				logger.Debugf("Skipping excluded directory '%s'.", fp)
				return filepath.SkipDir
			}
			return nil
		}

		stats.Checked++
		if onProgress != nil && stats.Checked%250 == 0 {
			onProgress(*stats)
		}

		// check if the item should be uploaded given the include and exclude patterns in the
		// configuration file. It uses relative Path from the source folder Path to facilitate
		// then set up of includePatterns and excludePatterns.

		if !job.Filter.IsAllowed(relativePath) {
			logger.Debugf("Skipping excluded file '%s'.", fp)
			return nil
		}

		// check completed uploads db for previous uploads
		if job.FileTracker.IsUploaded(fp) {
			stats.Skipped++
			logger.Debugf("Skipping already uploaded file '%s'.", fp)
			return nil
		}

		albumName := job.albumName(relativePath, fi.ModTime())
		logger.Debugf("Adding file '%s' to the upload list for album '%s'.", fp, albumName)

		stats.Queued++
		*reqs = append(*reqs, FileItem{
			Path:      fp,
			AlbumName: albumName,
		})
		return nil
	}
}

// RelativePath returns a path relative to the base.
// If a relative path could not be calculated or it contains ' ../`,
// returns the original path.
func RelativePath(base string, path string) string {
	rp, err := filepath.Rel(base, path)
	if err != nil {
		return path
	}
	if strings.HasPrefix(rp, "../") {
		return path
	}
	return rp
}
