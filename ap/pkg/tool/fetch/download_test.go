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
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/scoped"
)

func sha256Digest(content []byte) string {
	sum := sha256.Sum256(content)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func withSyncServer(t *testing.T, handler http.HandlerFunc, run func(t *testing.T, ctx context.Context, serverURL string)) {
	t.Helper()
	server := httptest.NewServer(handler)
	defer server.Close()
	client := server.Client()
	transport := client.Transport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	client.Transport = transport
	synctest.Test(t, func(t *testing.T) {
		run(t, scoped.WithHTTPClient(t.Context(), client), server.URL)
	})
}

func assertDirFileCount(t *testing.T, dir string, want int) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading temp dir: %v", err)
	}
	if len(entries) != want {
		t.Errorf("temp dir %s file count = %d, want %d", dir, len(entries), want)
	}
}

func TestDownload_Success(t *testing.T) {
	content := []byte("download test content")
	hasher := sha256.New()
	hasher.Write(content)
	digest := "sha256:" + hex.EncodeToString(hasher.Sum(nil))
	var gotUserAgent string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUserAgent = r.Header.Get("User-Agent")
		_, _ = w.Write(content)
	}))
	defer server.Close()

	tempDir := t.TempDir()
	path, err := Download(t.Context(), server.URL, digest, tempDir)
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	defer func() {
		_ = os.Remove(path)
	}()

	if gotUserAgent != userAgent {
		t.Errorf("User-Agent = %q, want %q", gotUserAgent, userAgent)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading downloaded file: %v", err)
	}
	if string(data) != string(content) {
		t.Errorf("content mismatch: got %q, want %q", string(data), string(content))
	}
}

func TestDownload_DigestMismatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("bad content"))
	}))
	defer server.Close()

	tempDir := t.TempDir()
	_, err := Download(t.Context(), server.URL, "sha256:0000000000000000000000000000000000000000000000000000000000000000", tempDir)
	if err == nil {
		t.Fatal("expected checksum mismatch error, got nil")
	}
	if !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("expected error to mention checksum mismatch, got %v", err)
	}
	assertDirFileCount(t, tempDir, 0)
}

func TestDownload_HTTPError(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	tempDir := t.TempDir()
	_, err := Download(t.Context(), server.URL, "", tempDir)
	if err == nil {
		t.Fatal("expected HTTP error, got nil")
	}
	if attempts.Load() != 1 {
		t.Errorf("attempts = %d, want 1", attempts.Load())
	}
	assertDirFileCount(t, tempDir, 0)
}

func TestDigest(t *testing.T) {
	content := []byte("digest test content")
	hasher := sha256.New()
	hasher.Write(content)
	expectedDigest := "sha256:" + hex.EncodeToString(hasher.Sum(nil))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(content)
	}))
	defer server.Close()

	d, err := Digest(t.Context(), server.URL)
	if err != nil {
		t.Fatalf("Digest failed: %v", err)
	}
	if d != expectedDigest {
		t.Errorf("got digest %q, want %q", d, expectedDigest)
	}
}

func TestFetch_Retry(t *testing.T) {
	content := []byte("retried download content")
	digest := sha256Digest(content)
	fixedNow := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	t.Run("Download retries 618 503 429 and verifies checksum", func(t *testing.T) {
		var attempts atomic.Int32
		withSyncServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("User-Agent") != userAgent {
				t.Errorf("User-Agent = %q, want %q", r.Header.Get("User-Agent"), userAgent)
			}
			switch attempts.Add(1) {
			case 1:
				w.WriteHeader(618)
			case 2:
				w.WriteHeader(http.StatusServiceUnavailable)
			case 3:
				w.Header().Set("Retry-After", "5")
				w.WriteHeader(http.StatusTooManyRequests)
			default:
				_, _ = w.Write(content)
			}
		}, func(t *testing.T, ctx context.Context, serverURL string) {
			tempDir := t.TempDir()
			start := time.Now()
			path, err := Download(ctx, serverURL, digest, tempDir)
			if err != nil {
				t.Fatalf("Download failed: %v", err)
			}
			if attempts.Load() != 4 || time.Since(start) != 8*time.Second {
				t.Errorf("attempts=%d elapsed=%v, want 4 and 8s", attempts.Load(), time.Since(start))
			}
			assertDirFileCount(t, tempDir, 1)
			if data, err := os.ReadFile(path); err != nil || string(data) != string(content) {
				t.Errorf("read %q: data=%q err=%v", path, string(data), err)
			}
		})
	})

	t.Run("Download retries truncated body without leaking partial file", func(t *testing.T) {
		var attempts atomic.Int32
		withSyncServer(t, func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) == 1 {
				w.Header().Set("Content-Length", "100")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("partial"))
				if flusher, ok := w.(http.Flusher); ok {
					flusher.Flush()
				}
				if hijacker, ok := w.(http.Hijacker); ok {
					if conn, _, err := hijacker.Hijack(); err == nil {
						_ = conn.Close()
					}
				}
				return
			}
			_, _ = w.Write(content)
		}, func(t *testing.T, ctx context.Context, serverURL string) {
			tempDir := t.TempDir()
			if _, err := Download(ctx, serverURL, digest, tempDir); err != nil {
				t.Fatalf("Download failed: %v", err)
			}
			if attempts.Load() != 2 {
				t.Errorf("attempts = %d, want 2", attempts.Load())
			}
			assertDirFileCount(t, tempDir, 1)
		})
	})

	t.Run("Download fails fast on oversized Retry-After", func(t *testing.T) {
		for _, header := range []string{"3600", "9223372036854775807", "99999999999999999999999", fixedNow.Add(2 * time.Hour).Format(http.TimeFormat)} {
			var attempts atomic.Int32
			withSyncServer(t, func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				w.Header().Set("Retry-After", header)
				w.WriteHeader(http.StatusTooManyRequests)
			}, func(t *testing.T, ctx context.Context, serverURL string) {
				ctx = scoped.WithNow(ctx, func() time.Time { return fixedNow })
				tempDir := t.TempDir()
				if _, err := Download(ctx, serverURL, "", tempDir); err == nil || !strings.Contains(err.Error(), "HTTP status 429") {
					t.Fatalf("Retry-After %q: error = %v, want HTTP status 429", header, err)
				}
				if attempts.Load() != 1 {
					t.Errorf("Retry-After %q: attempts = %d, want 1", header, attempts.Load())
				}
				assertDirFileCount(t, tempDir, 0)
			})
		}
	})

	t.Run("Download exhausts persistent 618 without leaking temp files", func(t *testing.T) {
		var attempts atomic.Int32
		withSyncServer(t, func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			w.WriteHeader(618)
		}, func(t *testing.T, ctx context.Context, serverURL string) {
			tempDir := t.TempDir()
			if _, err := Download(ctx, serverURL, "", tempDir); err == nil || !strings.Contains(err.Error(), "HTTP status 618") {
				t.Fatalf("error = %v, want HTTP status 618", err)
			}
			if attempts.Load() != maxAttempts {
				t.Errorf("attempts = %d, want %d", attempts.Load(), maxAttempts)
			}
			assertDirFileCount(t, tempDir, 0)
		})
	})

	t.Run("Download cancels Retry-After wait on context deadline", func(t *testing.T) {
		var attempts atomic.Int32
		withSyncServer(t, func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		}, func(t *testing.T, ctx context.Context, serverURL string) {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			tempDir := t.TempDir()
			if _, err := Download(ctx, serverURL, "", tempDir); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("error = %v, want context.DeadlineExceeded", err)
			}
			if attempts.Load() != 1 {
				t.Errorf("attempts = %d, want 1", attempts.Load())
			}
			assertDirFileCount(t, tempDir, 0)
		})
	})

	t.Run("Digest retries 618 and HTTP-date Retry-After", func(t *testing.T) {
		var attempts atomic.Int32
		withSyncServer(t, func(w http.ResponseWriter, r *http.Request) {
			switch attempts.Add(1) {
			case 1:
				w.WriteHeader(618)
			case 2:
				w.Header().Set("Retry-After", fixedNow.Add(3*time.Second).Format(http.TimeFormat))
				w.WriteHeader(http.StatusRequestTimeout)
			default:
				_, _ = w.Write(content)
			}
		}, func(t *testing.T, ctx context.Context, serverURL string) {
			ctx = scoped.WithNow(ctx, func() time.Time { return fixedNow })
			start := time.Now()
			got, err := Digest(ctx, serverURL)
			if err != nil || got != digest {
				t.Fatalf("Digest = (%q, %v), want (%q, nil)", got, err, digest)
			}
			if attempts.Load() != 3 || time.Since(start) != 4*time.Second {
				t.Errorf("attempts=%d elapsed=%v, want 3 and 4s", attempts.Load(), time.Since(start))
			}
		})
	})
}
