package push

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gphotosuploader/google-photos-api-client-go/v3/uploader"
	"github.com/pkg/errors"
	"google.golang.org/api/googleapi"
)

const (
	defaultSimpleUploadMaxBytes = 50 * 1024 * 1024 // 50 MiB
	maxRateLimitRetries         = 6
	maxTransientRetries         = 3
)

// RetryCallback is invoked whenever an upload retries after a rate limit or transient error.
type RetryCallback func(filePath string, attempt int, wait time.Duration, reason string, err error)

// hybridUploader uses SimpleUploader (single HTTP round-trip, no double-close)
// for normal files and falls back to ResumableUploader for large videos.
// It retries automatically with exponential backoff on HTTP 429 rate limits
// and transient 5xx/network errors.
type hybridUploader struct {
	simple    *uploader.SimpleUploader
	resumable *uploader.ResumableUploader
	maxSimple int64
	onRetry   RetryCallback
}

func (h *hybridUploader) UploadFile(ctx context.Context, filePath string) (string, error) {
	useSimple := false
	if info, err := os.Stat(filePath); err == nil && info.Size() <= h.maxSimple {
		useSimple = true
	}

	backoff := 5 * time.Second
	for attempt := 0; ; attempt++ {
		var (
			token string
			err   error
		)
		if useSimple {
			token, err = h.simple.UploadFile(ctx, filePath)
		} else {
			token, err = h.resumable.UploadFile(ctx, filePath)
		}
		if err == nil {
			return token, nil
		}

		reason, maxRetries, ok := classifyRetryable(err)
		if !ok || attempt >= maxRetries {
			return "", err
		}

		if h.onRetry != nil {
			h.onRetry(filePath, attempt+1, backoff, reason, err)
		}

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case <-timer.C:
		}
		backoff *= 2
		if backoff > 60*time.Second {
			backoff = 60 * time.Second
		}
	}
}

func classifyRetryable(err error) (reason string, maxRetries int, ok bool) {
	if isRateLimitError(err) {
		return "429 rate limit", maxRateLimitRetries, true
	}
	if isTransientError(err) {
		return "transient error", maxTransientRetries, true
	}
	return "", 0, false
}

func isRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *googleapi.Error
	if errors.As(err, &apiErr) && apiErr.Code == http.StatusTooManyRequests {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "response code 429") || strings.Contains(msg, "Quota exceeded for quota metric")
}

func isTransientError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *googleapi.Error
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case http.StatusInternalServerError,
			http.StatusBadGateway,
			http.StatusServiceUnavailable,
			http.StatusGatewayTimeout:
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"eof",
		"connection reset",
		"broken pipe",
		"timeout",
		"temporarily unavailable",
		"http2: client connection lost",
		"response code 500",
		"response code 502",
		"response code 503",
		"response code 504",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}
