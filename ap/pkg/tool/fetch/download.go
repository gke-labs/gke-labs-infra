// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package fetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/scoped"
)

const (
	userAgent         = "gke-labs-ap"
	maxAttempts       = 4
	initialRetryDelay = 1 * time.Second
	maxRetryAfter     = 60 * time.Second
)

// Download downloads a file from downloadURL to a temporary file in dir, verifying its SHA-256 digest
// if expectedDigest is non-empty. On success, it returns the path to the downloaded temporary file.
// The caller is responsible for removing or renaming the file when finished.
func Download(ctx context.Context, downloadURL, expectedDigest, dir string) (string, error) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("failed to create directory %s: %w", dir, err)
	}

	var tempPath, actualHash string
	if err := fetchWithRetry(ctx, downloadURL, func(body io.Reader) (bool, error) {
		tempFile, err := os.CreateTemp(dir, "download-*.tmp")
		if err != nil {
			return false, fmt.Errorf("failed to create temporary file: %w", err)
		}
		hasher := sha256.New()
		_, copyErr := io.Copy(io.MultiWriter(tempFile, hasher), body)
		closeErr := tempFile.Close()
		if copyErr != nil {
			if closeErr != nil {
				scoped.Log(ctx).Fine("failed to close temporary file", "path", tempFile.Name(), "error", closeErr)
			}
			removeTempFile(ctx, tempFile.Name())
			return true, fmt.Errorf("failed writing downloaded file: %w", copyErr)
		}
		if closeErr != nil {
			removeTempFile(ctx, tempFile.Name())
			return false, fmt.Errorf("failed closing downloaded file: %w", closeErr)
		}
		tempPath = tempFile.Name()
		actualHash = hex.EncodeToString(hasher.Sum(nil))
		return false, nil
	}); err != nil {
		return "", err
	}

	if expectedDigest != "" {
		expectedHash := strings.TrimPrefix(expectedDigest, "sha256:")
		if !strings.EqualFold(actualHash, expectedHash) {
			removeTempFile(ctx, tempPath)
			return "", fmt.Errorf("checksum mismatch: expected %s, got %s", expectedHash, actualHash)
		}
	}

	return tempPath, nil
}

func removeTempFile(ctx context.Context, path string) {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		scoped.Log(ctx).Fine("failed to remove temporary file", "path", path, "error", err)
	}
}

// Digest downloads from downloadURL, computes its SHA-256 hash without saving to disk,
// and returns it in "sha256:<hex>" format.
func Digest(ctx context.Context, downloadURL string) (string, error) {
	var digest string
	if err := fetchWithRetry(ctx, downloadURL, func(body io.Reader) (bool, error) {
		hasher := sha256.New()
		if _, err := io.Copy(hasher, body); err != nil {
			return true, fmt.Errorf("failed computing digest for %s: %w", downloadURL, err)
		}
		digest = "sha256:" + hex.EncodeToString(hasher.Sum(nil))
		return false, nil
	}); err != nil {
		return "", err
	}
	return digest, nil
}

func fetchWithRetry(ctx context.Context, downloadURL string, consume func(io.Reader) (bool, error)) error {
	var lastErr error
	for attempt := range maxAttempts {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("failed to download from %s: %w", downloadURL, err)
		}
		delay, retryable, err := fetchAttempt(ctx, downloadURL, initialRetryDelay<<attempt, consume)
		if err == nil {
			return nil
		}
		if !retryable || ctx.Err() != nil {
			return err
		}
		lastErr = err
		if attempt == maxAttempts-1 {
			break
		}
		scoped.Log(ctx).Warn("retrying download after transient error", "url", downloadURL, "attempt", attempt+1, "delay", delay, "error", err)
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return fmt.Errorf("failed to download from %s: %w", downloadURL, ctx.Err())
			case <-timer.C:
			}
		}
	}
	return lastErr
}

func fetchAttempt(ctx context.Context, downloadURL string, defaultDelay time.Duration, consume func(io.Reader) (bool, error)) (time.Duration, bool, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return 0, false, fmt.Errorf("failed to create request for %s: %w", downloadURL, err)
	}
	request.Header.Set("User-Agent", userAgent)

	response, err := scoped.HTTPClient(ctx).Do(request)
	if err != nil {
		return defaultDelay, true, fmt.Errorf("failed to download from %s: %w", downloadURL, err)
	}
	defer func() {
		if closeErr := response.Body.Close(); closeErr != nil {
			scoped.Log(ctx).Fine("failed to close response body", "error", closeErr)
		}
	}()

	if response.StatusCode != http.StatusOK {
		statusErr := fmt.Errorf("failed to download from %s: HTTP status %s", downloadURL, response.Status)
		retryable := response.StatusCode == http.StatusRequestTimeout ||
			response.StatusCode == http.StatusTooManyRequests ||
			response.StatusCode >= http.StatusInternalServerError
		if !retryable {
			return 0, false, statusErr
		}
		delay, ok := retryDelay(ctx, response.Header.Get("Retry-After"), defaultDelay)
		return delay, ok, statusErr
	}

	if retryable, err := consume(response.Body); err != nil {
		return defaultDelay, retryable, err
	}
	return 0, false, nil
}

func retryDelay(ctx context.Context, header string, defaultDelay time.Duration) (time.Duration, bool) {
	value := strings.TrimSpace(header)
	if value == "" {
		return defaultDelay, true
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds < 0 {
			return defaultDelay, true
		}
		if seconds > int64(maxRetryAfter/time.Second) {
			return 0, false
		}
		return time.Duration(seconds) * time.Second, true
	} else if errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(value, "-") {
		return 0, false
	}
	retryAt, err := http.ParseTime(value)
	if err != nil {
		scoped.Log(ctx).Fine("failed to parse Retry-After header", "header", value, "error", err)
		return defaultDelay, true
	}
	delay := max(0, retryAt.Sub(scoped.Now(ctx)))
	if delay > maxRetryAfter {
		return 0, false
	}
	return delay, true
}
