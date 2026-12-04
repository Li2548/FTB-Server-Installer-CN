package util

import (
	"bytes"
	"context"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pterm/pterm"
)

type Download struct {
	rootPath           *os.Root
	relPath            string
	reqURLs            []string
	hash               hash.Hash
	checksum           []byte
	deleteOnError      bool
	checkContentLength bool
	Progress           float64
	CancelFunc         context.CancelFunc
	Timeout            time.Duration
}

// NewDownload validates sources before any network or file side effects.
// Preconditions: rootPath is open, relPath is nonempty, and all sources are HTTP(S) URLs.
// Postconditions: a download owns a copy of its sources; invalid input returns an error.
func NewDownload(rootPath *os.Root, relPath string, reqUrl string, mirrors ...string) (*Download, error) {
	if rootPath == nil || relPath == "" {
		return nil, fmt.Errorf("download root and relative path are required")
	}
	urls := append([]string{reqUrl}, mirrors...)
	if _, err := DownloadURLs(urls); err != nil {
		return nil, err
	}
	return &Download{
		reqURLs:            urls,
		rootPath:           rootPath,
		relPath:            relPath,
		checkContentLength: false,
		Timeout:            DlTimeout,
	}, nil
}

// Do downloads from BMCLAPI, MCIM, then the original sources until one verifies.
// Preconditions: the root remains open; this Download is used by one goroutine at a time.
// Postconditions: success writes the response and verifies the configured checksum/length.
// Invariant: each source starts with a fresh checksum and its own timeout.
// Side effects: HTTP GET, destination creation/replacement, and configured mismatch cleanup.
// Source failures trigger fallback; exhaustion returns every source's error.
func (dl *Download) Do() error {
	return tryDownloadURLs(dl.reqURLs, dl.downloadURL)
}

// downloadURL attempts one validated source and writes its response into the rooted destination.
// The root and timeout must remain valid; success satisfies the configured length and checksum.
// The checksum resets before each attempt; request, write and verification failures return errors.
func (dl *Download) downloadURL(rawURL string) error {
	ctx, cancel := context.WithTimeout(context.Background(), dl.Timeout)
	dl.CancelFunc = cancel
	defer dl.Cancel()

	if dl.hash != nil {
		dl.hash.Reset()
	}
	req, err := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
	if err != nil {
		return err
	}

	if req.URL.Host == "edge.forgecdn.net" && strings.HasPrefix(req.URL.Path, "/files/") {
		req.Header.Set("x-api-key", CfApiKey)
	}
	req.Header.Set("User-Agent", UserAgent)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		pterm.Debug.Printfln("Headers: %+v", resp.Header)
		return fmt.Errorf("failed to download file from %s: bad status %s", rawURL, resp.Status)
	}
	if dl.checkContentLength && resp.ContentLength < 1 {
		pterm.Debug.Printfln("Headers: %+v", resp.Header)
		return fmt.Errorf("invalid content length: %d", resp.ContentLength)
	}

	b := resp.Body
	err = dl.write(b)
	if err != nil {
		return err
	}

	return nil
}

func (dl *Download) write(b io.ReadCloser) error {
	// Check if the destination directory exists
	destDir := filepath.Dir(dl.relPath)
	if err := dl.rootPath.MkdirAll(destDir, 0755); err != nil {
		return fmt.Errorf("failed to create directory: %s", err.Error())
	}

	f, err := dl.rootPath.OpenFile(dl.relPath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	defer f.Close()

	var writer io.Writer = f

	if dl.hash != nil {
		writer = io.MultiWriter(f, dl.hash)
	}

	if _, err = io.Copy(writer, b); err != nil {
		return fmt.Errorf("failed to write file: %s", err.Error())
	}

	if dl.hash != nil && dl.checksum != nil {
		sum := dl.hash.Sum(nil)
		if !bytes.Equal(dl.checksum, sum) {
			if dl.deleteOnError {
				if err := f.Close(); err != nil {
					return fmt.Errorf("checksum mismatch, failed to close file: %w", err)
				}
				if err := dl.rootPath.Remove(dl.relPath); err != nil {
					return fmt.Errorf("checksum mismatch, failed to remove file: %s", err.Error())
				}
			}
			return fmt.Errorf("checksum mismatch")
		}
	}
	return nil
}

func (dl *Download) CheckContentLength(check bool) {
	dl.checkContentLength = check
}

func (dl *Download) SetChecksum(hash hash.Hash, sum []byte, deleteOnError bool) {
	dl.hash = hash
	dl.checksum = sum
	dl.deleteOnError = deleteOnError
}

func (dl *Download) Cancel() {
	if dl.CancelFunc != nil {
		dl.CancelFunc()
	}
}
