package util

import (
	"errors"
	"fmt"
	"net/url"
)

// DownloadURLs validates and deduplicates sources in their supplied order.
// Preconditions: nonempty absolute HTTP(S) URLs without embedded credentials.
// Postconditions: original ordering is retained; invalid inputs return an error.
// This transformation has no I/O and never returns a partial list on failure.
func DownloadURLs(urls []string) ([]string, error) {
	if len(urls) == 0 {
		return nil, errors.New("at least one download URL is required")
	}
	result := make([]string, 0, len(urls))
	seen := make(map[string]bool, len(urls))
	for _, rawURL := range urls {
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Hostname() == "" || parsed.User != nil ||
			(parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Opaque != "" {
			return nil, fmt.Errorf("invalid download URL %q", rawURL)
		}
		if !seen[rawURL] {
			seen[rawURL] = true
			result = append(result, rawURL)
		}
	}
	return result, nil
}

// tryDownloadURLs runs each candidate once and preserves all failures for the caller.
// The callback owns HTTP/file side effects; a successful callback ends the search.
func tryDownloadURLs(urls []string, attempt func(string) error) error {
	candidates, err := DownloadURLs(urls)
	if err != nil {
		return err
	}
	failures := make([]error, 0, len(candidates))
	for _, candidate := range candidates {
		if err := attempt(candidate); err == nil {
			return nil
		} else {
			failures = append(failures, fmt.Errorf("%s: %w", candidate, err))
		}
	}
	return fmt.Errorf("all download sources failed: %w", errors.Join(failures...))
}
