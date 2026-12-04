package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"ftb-server-downloader/util"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	e2eFabricPath   = "/net/fabricmc/fabric-installer/1.0.0/fabric-installer-1.0.0.jar"
	e2eCursePath    = "/files/1/2/curse.jar"
	e2eModrinthPath = "/data/project/versions/version/modrinth.jar"
	e2eLibraryPath  = "/fixture/library.jar"
	e2eEscapedPath  = "/fixture/name%2Fwith%20space.jar?token=a%2Fb&part=1"
	e2eMediaPath    = "/files/9/9/media.jar"
)

// TestInstallerMirrors runs the documented CLI with existing unattended flags.
// Preconditions: the repository is writable; no live services or Java are needed.
// Postconditions: installation artifacts and observed HTTP ordering satisfy each scenario.
// Invariant: each subprocess has isolated flags, installation files, and HTTP fixtures.
// Any unexpected request or subprocess failure fails the test; fixtures never access the network.
func TestInstallerMirrors(t *testing.T) {
	tempRoot, err := filepath.Abs(filepath.Join("out", "e2e-test"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(tempRoot, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMP", tempRoot)
	t.Setenv("TEMP", tempRoot)
	t.Setenv("TMPDIR", tempRoot)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"preferred", "bmclapi-fallback", "mcim-fallback", "mcim-checksum", "all-failed", "forge", "forge-fallback", "neoforge", "neoforge-before-split", "forge-legacy"} {
		t.Run(scenario, func(t *testing.T) {
			workspace := t.TempDir()
			installDir := filepath.Join(workspace, "server")
			if scenario == "forge-legacy" {
				installDir = filepath.Join(workspace, "runner", "run directory", "server")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, executable, "-test.run=^TestInstallerMirrorProcess$")
			command.Dir = workspace
			command.Env = append(os.Environ(), "FTB_E2E_SCENARIO="+scenario, "FTB_E2E_INSTALL="+installDir)
			output, err := command.CombinedOutput()
			if scenario == "all-failed" {
				if ctx.Err() != nil {
					t.Fatalf("CLI timed out instead of reporting source failure: %v", ctx.Err())
				}
				if err == nil {
					t.Fatalf("all sources failed but CLI succeeded:\n%s", output)
				}
				if _, ok := err.(*exec.ExitError); !ok {
					t.Fatalf("expected nonzero CLI exit, got %v", err)
				}
				requests := e2eReadRequests(t, workspace)
				if !slices.Contains(requests, "https://mod.mcimirror.top"+e2eCursePath) || !slices.Contains(requests, "https://edge.forgecdn.net"+e2eCursePath) {
					t.Fatalf("failure must exhaust mirror and origin: %v", requests)
				}
				return
			}
			if err != nil {
				t.Fatalf("installer failed: %v\n%s", err, output)
			}
			artifacts := map[string]string{
				"mods/curse.jar":        "curse fixture",
				"mods/modrinth.jar":     "modrinth fixture",
				"libraries/library.jar": "library fixture",
				"libraries/escaped.jar": "escaped fixture",
				"mods/media.jar":        "media fixture",
			}
			loader := e2eLoaderFor(scenario)
			if scenario != "forge-legacy" {
				artifacts[loader.filename] = "loader installer fixture"
			}
			for name, content := range artifacts {
				actual, err := os.ReadFile(filepath.Join(installDir, filepath.FromSlash(name)))
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(actual, []byte(content)) {
					t.Errorf("%s content = %q, want %q", name, actual, content)
				}
			}
			if _, err := os.Stat(filepath.Join(installDir, ".manifest.json")); err != nil {
				t.Fatal(err)
			}
			requests := e2eReadRequests(t, workspace)
			e2eAssertRequestOrder(t, scenario, requests)
			if scenario == "forge-legacy" {
				e2eAssertLegacy(t, installDir, requests)
			}
		})
	}
}

// TestInstallerMirrorProcess invokes the highest-level user entry in an isolated process.
// Only the parent test sets its environment; ordinary test runs perform no installation.
// Existing CLI flags skip Java execution while retaining metadata, file downloads, hashes, and manifest writes.
// Preconditions: the parent supplies an isolated installation path and known scenario.
// Postconditions: main completes installation, or exits unsuccessfully on exhausted sources.
// Invariant: mocked transports prevent network access; the cached legacy Java marker is never executed.
// Missing environment values fail explicitly, and unexpected fixture states fail the subprocess.
func TestInstallerMirrorProcess(t *testing.T) {
	scenario, enabled := os.LookupEnv("FTB_E2E_SCENARIO")
	if !enabled {
		return
	}
	installDir := os.Getenv("FTB_E2E_INSTALL")
	if installDir == "" {
		t.Fatal("FTB_E2E_INSTALL is required")
	}
	fixture := &e2eTransport{scenario: scenario}
	util.CfApiKey = "fixture-curseforge-secret"
	http.DefaultClient.Transport = fixture
	util.ReqClient.GetClient().Transport = fixture
	flag.CommandLine = flag.NewFlagSet("serverinstaller", flag.ExitOnError)
	os.Args = []string{"serverinstaller", "-pack", "1", "-version", "1", "-auto", "-no-java", "-skip-modloader", "-dir", installDir}
	if scenario == "forge-legacy" {
		// This cached Java marker is inspected but never executed by the legacy ZIP path.
		javaPath := filepath.Join(installDir, "jre", "17", "bin", "java")
		if runtime.GOOS == "windows" {
			javaPath += ".exe"
		}
		if runtime.GOOS == "darwin" {
			javaPath = filepath.Join(installDir, "jre", "17", "Contents", "Home", "bin", "java")
		}
		if err := os.MkdirAll(filepath.Dir(javaPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(javaPath, []byte("must never be executed"), 0644); err != nil {
			t.Fatal(err)
		}
		os.Args = []string{"serverinstaller", "-pack", "1", "-version", "1", "-auto", "-force", "-dir", installDir}
	}
	main()
	encoded, err := json.Marshal(fixture.requests)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("requests.json", encoded, 0644); err != nil {
		t.Fatal(err)
	}
}

type e2eTransport struct {
	mu        sync.Mutex
	scenario  string
	requests  []string
	installer []byte
}

// RoundTrip implements the public HTTP transport contract without live network calls.
// Requests are recorded under a mutex because the CLI downloads files concurrently.
// Responses are deterministic for a scenario and URL; unsupported requests return explicit errors.
// Preconditions: method is GET or HEAD and URL belongs to this fixture's declared responses.
// Postconditions: the observed request is durably recorded before returning a response or error.
// Invariant: the CurseForge secret never appears in mirror requests; unexpected methods fail explicitly.
func (fixture *e2eTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	fixture.mu.Lock()
	observed := request.URL.String()
	if request.Method == http.MethodHead {
		observed = "HEAD " + observed
	}
	fixture.requests = append(fixture.requests, observed)
	encoded, err := json.Marshal(fixture.requests)
	if err == nil {
		err = os.WriteFile("requests.json.next", encoded, 0644)
	}
	if err == nil {
		err = os.Rename("requests.json.next", "requests.json")
	}
	fixture.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if (request.URL.Host == "bmclapi2.bangbang93.com" || request.URL.Host == "mod.mcimirror.top") && request.Header.Get("x-api-key") != "" {
		return nil, fmt.Errorf("CurseForge credential sent to mirror")
	}
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		return nil, fmt.Errorf("unexpected fixture method: %s", request.Method)
	}
	if ((fixture.scenario == "bmclapi-fallback" || fixture.scenario == "forge-fallback") && request.URL.Host == "bmclapi2.bangbang93.com") ||
		(fixture.scenario == "mcim-fallback" && request.URL.Host == "mod.mcimirror.top") {
		return e2eResponse(request, http.StatusServiceUnavailable, []byte("fixture unavailable")), nil
	}
	if fixture.scenario == "all-failed" && request.URL.Path == e2eCursePath {
		return e2eResponse(request, http.StatusServiceUnavailable, []byte("all sources unavailable")), nil
	}
	if fixture.scenario == "mcim-checksum" && request.URL.Host == "mod.mcimirror.top" && request.URL.Path == e2eCursePath {
		return e2eResponse(request, http.StatusOK, []byte("corrupt mirror bytes")), nil
	}
	if fixture.scenario == "forge-legacy" && request.Method == http.MethodHead && strings.HasSuffix(request.URL.Path, "installer.jar") {
		return e2eResponse(request, http.StatusNotFound, nil), nil
	}
	path := request.URL.EscapedPath()
	if request.URL.RawQuery != "" {
		path += "?" + request.URL.RawQuery
	}
	body, err := fixture.body(request.URL.Host, path)
	if err != nil {
		return nil, err
	}
	return e2eResponse(request, http.StatusOK, body), nil
}

func e2eResponse(request *http.Request, status int, body []byte) *http.Response {
	return &http.Response{
		StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header: http.Header{"Content-Type": []string{"application/json"}},
		Body:   io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)), Request: request,
	}
}

func (fixture *e2eTransport) body(host, path string) ([]byte, error) {
	loader := e2eLoaderFor(fixture.scenario)
	if host+path == "bmclapi2.bangbang93.com/maven"+loader.path ||
		host+path == loader.host+loader.originPrefix+loader.path ||
		host+path == "neoforged.forgecdn.net"+loader.originPrefix+loader.path {
		if fixture.installer != nil {
			return fixture.installer, nil
		}
		if fixture.scenario == "forge-legacy" {
			return e2eZip("forge-entry.txt", "forge bytes"), nil
		}
		return []byte("loader installer fixture"), nil
	}
	switch host + path {
	case "api.github.com/repos/FTBTeam/FTB-Server-Installer/releases/latest","api.github.com/repos/Li2548/FTB-Server-Installer-CN/releases/latest":
		return []byte(`{"tag_name":"v0.0.0-beta.0","name":"fixture","prerelease":false,"draft":false}`), nil
	case "api.feed-the-beast.com/v1/modpacks/modpack/1":
		return []byte(`{"id":1,"name":"Mirror fixture","versions":[{"id":1,"type":"release"}]}`), nil
	case "api.feed-the-beast.com/v1/modpacks/modpack/1/1":
		return e2ePackVersion(fixture.scenario), nil
	case "api.feed-the-beast.com/v1/modpacks/modpack/1/1/serverInstall/success", "api.feed-the-beast.com/v1/modpacks/modpack/1/1/serverInstall/failure":
		return []byte(`{}`), nil
	case "bmclapi2.bangbang93.com/fabric-meta/v2/versions/installer", "meta.fabricmc.net/v2/versions/installer":
		return []byte(fmt.Sprintf(`[{"url":"https://maven.fabricmc.net%s","version":"1.0.0","stable":true}]`, e2eFabricPath)), nil
	case "mod.mcimirror.top" + e2eCursePath, "edge.forgecdn.net" + e2eCursePath:
		return []byte("curse fixture"), nil
	case "mod.mcimirror.top" + e2eModrinthPath, "cdn.modrinth.com" + e2eModrinthPath:
		return []byte("modrinth fixture"), nil
	case "bmclapi2.bangbang93.com/maven" + e2eLibraryPath, "cdn.feed-the-beast.com" + e2eLibraryPath, "libraries.minecraft.net" + e2eLibraryPath:
		return []byte("library fixture"), nil
	case "bmclapi2.bangbang93.com/maven" + e2eEscapedPath, "libraries.minecraft.net" + e2eEscapedPath:
		return []byte("escaped fixture"), nil
	case "mediafilez.forgecdn.net" + e2eMediaPath:
		return []byte("media fixture"), nil
	case "bmclapi2.bangbang93.com/mc/game/version_manifest.json", "launchermeta.mojang.com/mc/game/version_manifest.json":
		return []byte(`{"versions":[{"id":"1.5.1","url":"https://piston-meta.mojang.com/fixture/1.5.1.json"}]}`), nil
	case "bmclapi2.bangbang93.com/fixture/1.5.1.json", "piston-meta.mojang.com/fixture/1.5.1.json":
		server := e2eZip("vanilla-entry.txt", "vanilla bytes")
		sum := sha1.Sum(server)
		return []byte(fmt.Sprintf(`{"downloads":{"server":{"url":"https://piston-data.mojang.com/fixture/server.jar","sha1":"%x","size":%d}}}`, sum, len(server))), nil
	case "bmclapi2.bangbang93.com/fixture/server.jar", "piston-data.mojang.com/fixture/server.jar":
		return e2eZip("vanilla-entry.txt", "vanilla bytes"), nil
	default:
		return nil, fmt.Errorf("unexpected fixture URL: https://%s%s", host, path)
	}
}

func e2ePackVersion(scenario string) []byte {
	files := make([]map[string]any, 0, 3)
	for _, item := range []struct {
		name, path, source, body string
		mirrors                  []string
	}{
		{"curse.jar", "mods", "https://edge.forgecdn.net" + e2eCursePath, "curse fixture", nil},
		{"modrinth.jar", "mods", "https://cdn.modrinth.com" + e2eModrinthPath, "modrinth fixture", nil},
		{"library.jar", "libraries", "https://cdn.feed-the-beast.com" + e2eLibraryPath, "library fixture", []string{"https://libraries.minecraft.net" + e2eLibraryPath}},
		{"escaped.jar", "libraries", "https://libraries.minecraft.net" + e2eEscapedPath, "escaped fixture", nil},
		{"media.jar", "mods", "https://mediafilez.forgecdn.net" + e2eMediaPath, "media fixture", nil},
	} {
		sum := sha1.Sum([]byte(item.body))
		files = append(files, map[string]any{"name": item.name, "path": item.path, "url": item.source, "sha1": hex.EncodeToString(sum[:]), "mirrors": item.mirrors})
	}
	loader := e2eLoaderFor(scenario)
	version := map[string]any{
		"id": 1, "name": "1.0", "files": files,
		"targets": []map[string]string{
			{"type": "game", "name": "minecraft", "version": loader.minecraft},
			{"type": "modloader", "name": loader.name, "version": loader.version},
			{"type": "runtime", "name": "java", "version": "17"},
		},
		"specs": map[string]int{"minimum": 512, "recommended": 1024},
	}
	encoded, err := json.Marshal(version)
	if err != nil {
		panic(err)
	}
	return encoded
}

// e2eAssertRequestOrder checks externally observed requests rather than source text.
// Failed mirrors must precede their origin; successful mirrors must prevent origin requests.
func e2eAssertRequestOrder(t *testing.T, scenario string, requests []string) {
	t.Helper()
	bmclapiFailed := scenario == "bmclapi-fallback" || scenario == "forge-fallback"
	loader := e2eLoaderFor(scenario)
	type sourcePair struct {
		mirror, origin string
		failed         bool
	}
	pairs := []sourcePair{
		{"https://bmclapi2.bangbang93.com/maven" + loader.path, "https://" + loader.host + loader.originPrefix + loader.path, bmclapiFailed},
		{"https://bmclapi2.bangbang93.com/maven" + e2eLibraryPath, "https://cdn.feed-the-beast.com" + e2eLibraryPath, bmclapiFailed},
		{"https://bmclapi2.bangbang93.com/maven" + e2eEscapedPath, "https://libraries.minecraft.net" + e2eEscapedPath, bmclapiFailed},
		{"https://mod.mcimirror.top" + e2eCursePath, "https://edge.forgecdn.net" + e2eCursePath, scenario == "mcim-fallback" || scenario == "mcim-checksum"},
		{"https://mod.mcimirror.top" + e2eModrinthPath, "https://cdn.modrinth.com" + e2eModrinthPath, scenario == "mcim-fallback"},
	}
	if loader.name == "fabric" {
		pairs = append(pairs, sourcePair{"https://bmclapi2.bangbang93.com/fabric-meta/v2/versions/installer", "https://meta.fabricmc.net/v2/versions/installer", bmclapiFailed})
	}
	if loader.name == "forge" {
		pairs = append(pairs, sourcePair{"HEAD https://bmclapi2.bangbang93.com/maven" + loader.path, "HEAD https://" + loader.host + loader.originPrefix + loader.path, bmclapiFailed})
	}
	for _, pair := range pairs {
		mirrorIndex := slices.Index(requests, pair.mirror)
		originIndex := slices.Index(requests, pair.origin)
		if mirrorIndex < 0 {
			t.Errorf("mirror was not requested: %s\n%s", pair.mirror, strings.Join(requests, "\n"))
		}
		if pair.failed {
			if originIndex <= mirrorIndex {
				t.Errorf("origin must follow failed mirror: %s before %s; requests=%v", pair.mirror, pair.origin, requests)
			}
		} else if originIndex >= 0 {
			t.Errorf("successful mirror unexpectedly reached origin: %s", pair.origin)
		}
	}
	if !slices.Contains(requests, "https://mediafilez.forgecdn.net"+e2eMediaPath) {
		t.Error("mediafilez origin was not requested")
	}
	if slices.Contains(requests, "https://mod.mcimirror.top"+e2eMediaPath) {
		t.Error("mediafilez must not be rewritten to MCIM")
	}
}

type e2eLoader struct {
	name, minecraft, version, host, originPrefix, path, filename string
}

func e2eLoaderFor(scenario string) e2eLoader {
	switch scenario {
	case "preferred", "bmclapi-fallback", "mcim-fallback", "mcim-checksum", "all-failed":
		return e2eLoader{"fabric", "1.20.1", "0.15.0", "maven.fabricmc.net", "", e2eFabricPath, "fabric-installer-1.0.0.jar"}
	case "forge", "forge-fallback":
		return e2eLoader{"forge", "1.20.1", "47.1.0", "maven.minecraftforge.net", "", "/net/minecraftforge/forge/1.20.1-47.1.0/forge-1.20.1-47.1.0-installer.jar", "forge-1.20.1-47.1.0-installer.jar"}
	case "neoforge":
		return e2eLoader{"neoforge", "1.21.1", "21.1.1", "maven.neoforged.net", "/releases", "/net/neoforged/neoforge/21.1.1/neoforge-21.1.1-installer.jar", "neoforge-21.1.1-installer.jar"}
	case "neoforge-before-split":
		return e2eLoader{"neoforge", "1.20.1", "47.1.0", "maven.neoforged.net", "/releases", "/net/neoforged/forge/1.20.1-47.1.0/forge-1.20.1-47.1.0-installer.jar", "forge-1.20.1-47.1.0-installer.jar"}
	case "forge-legacy":
		return e2eLoader{"forge", "1.5.1", "7.7.2.1", "maven.minecraftforge.net", "", "/net/minecraftforge/forge/1.5.1-7.7.2.1/forge-1.5.1-7.7.2.1-universal.zip", "forge-1.5.1-7.7.2.1-universal.zip"}
	default:
		panic("unexpected e2e scenario: " + scenario)
	}
}

func e2eReadRequests(t *testing.T, workspace string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(workspace, "requests.json"))
	if err != nil {
		t.Fatal(err)
	}
	var requests []string
	if err := json.Unmarshal(raw, &requests); err != nil {
		t.Fatal(err)
	}
	return requests
}

func e2eZip(name, content string) []byte {
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	entry, err := writer.Create(name)
	if err != nil {
		panic(err)
	}
	if _, err := io.WriteString(entry, content); err != nil {
		panic(err)
	}
	if err := writer.Close(); err != nil {
		panic(err)
	}
	return buffer.Bytes()
}

// e2eAssertLegacy checks the installed archive, startup script, and observed downloads.
// Preconditions: the CLI completed the legacy Forge fixture in the supplied directory.
// Postconditions: artifacts remain under that directory and the script starts the merged JAR.
// Invariant: checks use public installation outputs; missing or incorrect outputs fail the test.
func e2eAssertLegacy(t *testing.T, installDir string, requests []string) {
	t.Helper()
	scriptName := "start.sh"
	if runtime.GOOS == "windows" {
		scriptName = "start.bat"
	}
	script, err := os.ReadFile(filepath.Join(installDir, scriptName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), "-Xmx1024M -jar minecraft_server.1.5.1.jar nogui") {
		t.Fatalf("legacy startup script has an incorrect launch command: %s", script)
	}
	archive, err := zip.OpenReader(filepath.Join(installDir, "minecraft_server.1.5.1.jar"))
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	entries := make(map[string]string)
	for _, file := range archive.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		entries[file.Name] = string(body)
	}
	if entries["vanilla-entry.txt"] != "vanilla bytes" || entries["forge-entry.txt"] != "forge bytes" {
		t.Fatalf("merged legacy jar entries: %v", entries)
	}
	for _, path := range []string{"/mc/game/version_manifest.json", "/fixture/1.5.1.json", "/fixture/server.jar"} {
		if !slices.Contains(requests, "https://bmclapi2.bangbang93.com"+path) {
			t.Errorf("legacy path missing BMCLAPI request: %s", path)
		}
	}
}
