package modloaders

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// prepareNeoForgeInstaller creates an execution copy without modifying the download.
// Preconditions: source names a readable installer JAR in a writable install directory.
// Postconditions: the returned closed JAR contains both valid patched JSON objects.
// Invariant: only those two entries and invalidated signing records can change.
// The caller owns successful-copy cleanup; every preparation failure removes its copy.
// Missing/duplicate entries, invalid JSON and I/O failures return explicit errors.
func prepareNeoForgeInstaller(source string) (patchedPath string, err error) {
	archive, err := zip.OpenReader(source)
	if err != nil {
		return "", fmt.Errorf("open NeoForge installer: %w", err)
	}
	defer archive.Close()
	profiles := make(map[string][]byte, 2)
	changed := false
	for _, entry := range archive.File {
		if entry.Name != "install_profile.json" && entry.Name != "version.json" {
			continue
		}
		if _, exists := profiles[entry.Name]; exists {
			return "", fmt.Errorf("duplicate NeoForge profile %s", entry.Name)
		}
		original, readErr := readNeoForgeProfile(entry)
		if readErr != nil {
			return "", readErr
		}
		patched, patchErr := patchNeoForgeProfile(original)
		if patchErr != nil {
			return "", fmt.Errorf("%s: %w", entry.Name, patchErr)
		}
		profiles[entry.Name] = patched
		changed = changed || !bytes.Equal(original, patched)
	}
	if len(profiles) != 2 {
		return "", errors.New("NeoForge installer requires install_profile.json and version.json")
	}
	output, err := os.CreateTemp(filepath.Dir(source), ".neoforge-patched-*.jar")
	if err != nil {
		return "", fmt.Errorf("create NeoForge execution copy: %w", err)
	}
	copyPath := output.Name()
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(copyPath))
		}
	}()
	writer := zip.NewWriter(output)
	writeErr := writeNeoForgeArchive(writer, archive.File, profiles, changed)
	err = errors.Join(writeErr, writer.Close(), output.Close())
	if err != nil {
		return "", fmt.Errorf("write NeoForge execution copy: %w", err)
	}
	return copyPath, nil
}

func readNeoForgeProfile(entry *zip.File) ([]byte, error) {
	reader, err := entry.Open()
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", entry.Name, err)
	}
	data, readErr := io.ReadAll(reader)
	if err := errors.Join(readErr, reader.Close()); err != nil {
		return nil, fmt.Errorf("read %s: %w", entry.Name, err)
	}
	return data, nil
}

// patchNeoForgeProfile is a pure byte transformation of a JSON object.
// Preconditions: data is a JSON object; malformed or non-object values return errors.
// Postconditions: every literal NeoForge Maven hostname uses the post's CDN hostname.
// Invariant: whitespace, paths, hashes and other bytes remain unchanged; reapplication is idempotent.
func patchNeoForgeProfile(data []byte) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, fmt.Errorf("invalid NeoForge profile JSON: %w", err)
	}
	if object == nil {
		return nil, errors.New("NeoForge profile must be a JSON object")
	}
	return bytes.ReplaceAll(data, []byte("maven.neoforged.net"), []byte("neoforged.forgecdn.net")), nil
}

// writeNeoForgeArchive preserves files while recreating directory headers without payloads.
// Preconditions: profiles contains validated replacements; writer is open.
// Postconditions: all retained entries preserve their names and uncompressed contents.
// Invariant: directory entries are empty; regular files retain their raw compressed bytes.
// Non-empty directories and archive-writing failures return explicit errors.
func writeNeoForgeArchive(writer *zip.Writer, entries []*zip.File, profiles map[string][]byte, changed bool) error {
	for _, entry := range entries {
		// Modified signed resources invalidate .SF and signature blocks. Keep MANIFEST.MF
		// for Main-Class and installer metadata; the original JAR remains signed on disk.
		if changed && neoForgeSignature(entry.Name) {
			continue
		}
		if strings.HasSuffix(entry.Name, "/") {
			if entry.UncompressedSize64 != 0 {
				return fmt.Errorf("NeoForge directory %q contains file data", entry.Name)
			}
			// Empty Java ZIP directories can still have a Deflate stream. Copy
			// would write those compressed bytes into Go's directory writer.
			header := entry.FileHeader
			if _, err := writer.CreateHeader(&header); err != nil {
				return fmt.Errorf("create NeoForge directory %q: %w", entry.Name, err)
			}
			continue
		}
		data, isProfile := profiles[entry.Name]
		if !isProfile {
			if err := writer.Copy(entry); err != nil {
				return fmt.Errorf("copy NeoForge entry %q: %w", entry.Name, err)
			}
			continue
		}
		header := entry.FileHeader
		output, err := writer.CreateHeader(&header)
		if err != nil {
			return err
		}
		if _, err := output.Write(data); err != nil {
			return err
		}
	}
	return nil
}

func neoForgeSignature(name string) bool {
	upper := strings.ToUpper(name)
	base, inMeta := strings.CutPrefix(upper, "META-INF/")
	if !inMeta || strings.Contains(base, "/") {
		return false
	}
	return strings.HasPrefix(base, "SIG-") || strings.HasSuffix(base, ".SF") ||
		strings.HasSuffix(base, ".RSA") || strings.HasSuffix(base, ".DSA") || strings.HasSuffix(base, ".EC")
}
