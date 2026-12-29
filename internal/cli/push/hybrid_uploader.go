package push

import (
	"context"
	"os"

	"github.com/gphotosuploader/google-photos-api-client-go/v3/uploader"
)

const defaultSimpleUploadMaxBytes = 50 * 1024 * 1024 // 50 MiB

// hybridUploader uses SimpleUploader (single HTTP round-trip, no double-close)
// for normal files and falls back to ResumableUploader for large videos.
type hybridUploader struct {
	simple    *uploader.SimpleUploader
	resumable *uploader.ResumableUploader
	maxSimple int64
}

func (h *hybridUploader) UploadFile(ctx context.Context, filePath string) (string, error) {
	if info, err := os.Stat(filePath); err == nil && info.Size() <= h.maxSimple {
		return h.simple.UploadFile(ctx, filePath)
	}
	return h.resumable.UploadFile(ctx, filePath)
}
