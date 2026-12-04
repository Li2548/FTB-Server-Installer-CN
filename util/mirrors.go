package util

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const (
	bmclapiHost = "bmclapi2.bangbang93.com"
	mcimHost    = "mod.mcimirror.top"
)

// DownloadURLs is a pure, stable ordering of BMCLAPI, MCIM, then original URLs.
// Preconditions: inputs are absolute HTTP(S) URLs without embedded credentials.
// Postconditions: original URLs remain as fallbacks; duplicate URLs occur once.
// Invariant: input order is preserved within each priority group.
// Empty or malformed inputs return an explicit error and no partial list.
func DownloadURLs(urls []string) ([]string, error) {
	if len(urls) == 0 {
		return nil, errors.New("at least one download URL is required")
	}
	var preferred, secondary, original []string
	for _, rawURL := range urls {
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Hostname() == "" || parsed.User != nil ||
			(parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Opaque != "" {
			return nil, fmt.Errorf("invalid download URL %q", rawURL)
		}
		mirror := preferredMirror(parsed)
		switch strings.ToLower(mirror.Host) {
		case bmclapiHost:
			preferred = append(preferred, mirror.String())
		case mcimHost:
			secondary = append(secondary, mirror.String())
		}
		original = append(original, rawURL)
	}
	result := make([]string, 0, len(urls)*2)
	seen := make(map[string]bool, len(urls)*2)
	for _, group := range [][]string{preferred, secondary, original} {
		for _, candidate := range group {
			if !seen[candidate] {
				seen[candidate] = true
				result = append(result, candidate)
			}
		}
	}
	return result, nil
}

// preferredMirror preserves URL escaping and queries and only maps documented hosts.
// Preconditions: DownloadURLs validated the input. Postconditions: paths follow the documented prefix rules.
// Invariant: unknown hosts and explicit ports remain unchanged; no I/O occurs.
// Invalid values are rejected by the caller before this pure transformation.
func preferredMirror(source *url.URL) url.URL {
	mirror := *source
	prefix, trim := "", ""
	switch strings.ToLower(source.Host) {
	case "launchermeta.mojang.com", "launcher.mojang.com", "piston-meta.mojang.com", "piston-data.mojang.com", bmclapiHost:
		mirror.Host = bmclapiHost
	case "resources.download.minecraft.net":
		mirror.Host, prefix = bmclapiHost, "/assets"
	case "libraries.minecraft.net", "maven.fabricmc.net", "maven.minecraftforge.net":
		mirror.Host, prefix = bmclapiHost, "/maven"
	case "files.minecraftforge.net":
		if !strings.HasPrefix(source.Path, "/maven/") {
			return mirror
		}
		mirror.Host = bmclapiHost
	case "maven.neoforged.net", "neoforged.forgecdn.net":
		if !strings.HasPrefix(source.Path, "/releases/") {
			return mirror
		}
		mirror.Host, prefix, trim = bmclapiHost, "/maven", "/releases"
	case "meta.fabricmc.net":
		mirror.Host, prefix = bmclapiHost, "/fabric-meta"
	case "edge.forgecdn.net", "cdn.modrinth.com", mcimHost:
		mirror.Host = mcimHost
	case "api.modrinth.com":
		mirror.Host, prefix = mcimHost, "/modrinth"
	case "api.curseforge.com":
		mirror.Host, prefix = mcimHost, "/curseforge"
	default:
		return mirror
	}
	mirror.Scheme = "https"
	mirror.Path = prefix + strings.TrimPrefix(source.Path, trim)
	mirror.RawPath = prefix + strings.TrimPrefix(source.EscapedPath(), trim)
	return mirror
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

// GetMirrorJSON retrieves JSON through the preferred mirrors and original source.
// Preconditions: rawURL satisfies DownloadURLs; the response matches T's JSON schema.
// Postconditions: success returns decoded data; failures return T's zero value and an error.
// Each attempt uses a fresh value, so a failed response cannot contaminate a fallback.
// Side effects are HTTP GET requests through ReqClient; no files are written.
func GetMirrorJSON[T any](rawURL string) (T, error) {
	var result T
	err := tryDownloadURLs([]string{rawURL}, func(candidate string) error {
		result = *new(T)
		response, err := ReqClient.R().SetSuccessResult(&result).Get(candidate)
		if err != nil {
			return err
		}
		if !response.IsSuccessState() {
			return fmt.Errorf("unexpected HTTP status: %s", response.Status)
		}
		return nil
	})
	if err != nil {
		return *new(T), err
	}
	return result, nil
}

// HeadWithMirrors checks availability in the same order used for file downloads.
// Preconditions: rawURL satisfies DownloadURLs. No response body or file is retained.
// Success requires a 2xx response; exhaustion returns the per-source failures.
func HeadWithMirrors(rawURL string) error {
	return tryDownloadURLs([]string{rawURL}, func(candidate string) error {
		response, err := ReqClient.R().Head(candidate)
		if err != nil {
			return err
		}
		if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
			return fmt.Errorf("unexpected HTTP status: %s", response.Status)
		}
		return nil
	})
}
