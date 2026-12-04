package main

import (
	"archive/zip"
	"bytes"
	"context"
	"flag"
	"ftb-server-downloader/util"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestNeoForgeHotfix runs the documented CLI through a real JVM and a signed fixture.
// Preconditions: Go and a JDK are available; all mutable fixtures stay under ignored out/.
// Postconditions: both NeoForge coordinates install with patched profiles; invalid JARs fail.
// Invariant: HTTP is mocked and original installer bytes survive success and failure.
// Missing JDK tools skip this test explicitly; other failures fail the test.
func TestNeoForgeHotfix(t *testing.T) {
	for _, tool := range []string{"java", "javac", "keytool", "jarsigner"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("NeoForge JVM e2e requires JDK tool %s: %v", tool, err)
		}
	}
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
	fixtureDir := t.TempDir()
	source := filepath.Join(fixtureDir, "InstallerFixture.java")
	if err := os.WriteFile(source, []byte(neoForgeJavaFixture), 0644); err != nil {
		t.Fatal(err)
	}
	e2eJDK(t, "javac", "--release", "8", "-d", fixtureDir, source)
	class, err := os.ReadFile(filepath.Join(fixtureDir, "InstallerFixture.class"))
	if err != nil {
		t.Fatal(err)
	}
	original := neoForgeFixtureJAR(t, class, "signed")
	jarPath := filepath.Join(fixtureDir, "installer.jar")
	if err := os.WriteFile(jarPath, original, 0644); err != nil {
		t.Fatal(err)
	}
	// Java emits a non-empty Deflate stream even for an empty directory.
	// Include both Deflate and Store directories before signing the fixture.
	e2eJDK(t, "java", "-cp", fixtureDir, "DirectoryFixture", jarPath)
	archive, err := zip.OpenReader(jarPath)
	if err != nil {
		t.Fatal(err)
	}
	var deflatedDirectory, storedDirectory bool
	for _, entry := range archive.File {
		if entry.Name == "data/" {
			deflatedDirectory = entry.Method == zip.Deflate && entry.CompressedSize64 > 0 && entry.UncompressedSize64 == 0
		}
		if entry.Name == "META-INF/" {
			storedDirectory = entry.Method == zip.Store && entry.UncompressedSize64 == 0
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if !deflatedDirectory || !storedDirectory {
		t.Fatal("fixture requires compressed-empty and stored directory entries")
	}
	key := filepath.Join(fixtureDir, "fixture.p12")
	e2eJDK(t, "keytool", "-genkeypair", "-alias", "fixture", "-keyalg", "RSA", "-keystore", key, "-storepass", "fixture-password", "-keypass", "fixture-password", "-dname", "CN=Local Test Fixture", "-validity", "1", "-noprompt")
	e2eJDK(t, "jarsigner", "-keystore", key, "-storepass", "fixture-password", jarPath, "fixture")
	signed, err := os.ReadFile(jarPath)
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"signed", "before-split", "already-patched", "signed-already-patched", "missing", "invalid-json", "null-json", "array-json", "duplicate", "corrupt", "java-failed"} {
		t.Run(scenario, func(t *testing.T) {
			workspace := t.TempDir()
			payload := signed
			if scenario != "signed" && scenario != "before-split" && scenario != "java-failed" {
				payload = neoForgeFixtureJAR(t, class, scenario)
			}
			input := filepath.Join(workspace, "input.jar")
			if err := os.WriteFile(input, payload, 0644); err != nil {
				t.Fatal(err)
			}
			if scenario == "signed-already-patched" {
				e2eJDK(t, "jarsigner", "-keystore", key, "-storepass", "fixture-password", input, "fixture")
				payload, err = os.ReadFile(input)
				if err != nil {
					t.Fatal(err)
				}
			}
			installDir := filepath.Join(workspace, "server with spaces")
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, executable, "-test.run=^TestNeoForgeHotfixProcess$")
			command.Dir = workspace
			command.Env = append(os.Environ(), "FTB_NEOFORGE_SCENARIO="+scenario, "FTB_E2E_INSTALL="+installDir, "FTB_E2E_INPUT="+input)
			output, runErr := command.CombinedOutput()
			wantFailure := scenario == "missing" || scenario == "invalid-json" || scenario == "null-json" || scenario == "array-json" || scenario == "duplicate" || scenario == "corrupt" || scenario == "java-failed"
			if ctx.Err() != nil {
				t.Fatalf("CLI timed out: %v\n%s", ctx.Err(), output)
			}
			if (runErr != nil) != wantFailure {
				t.Fatalf("CLI error = %v, wantFailure = %t\n%s", runErr, wantFailure, output)
			}
			if wantFailure {
				expectedError := "NeoForge installer hotfix failed"
				if scenario == "java-failed" {
					expectedError = "neoforge installer failed with exit code 23"
				}
				if !strings.Contains(string(output), expectedError) {
					t.Fatalf("missing explicit error %q:\n%s", expectedError, output)
				}
			}
			loaderScenario := "neoforge"
			if scenario == "before-split" {
				loaderScenario = "neoforge-before-split"
			}
			originalPath := filepath.Join(installDir, e2eLoaderFor(loaderScenario).filename)
			actual, err := os.ReadFile(originalPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(actual, payload) {
				t.Fatal("original installer changed or was removed")
			}
			proof, proofErr := os.ReadFile(filepath.Join(installDir, "fixture-installed.txt"))
			if !wantFailure {
				if proofErr != nil || string(proof) != "mirror profiles verified" {
					t.Fatalf("real JVM did not verify profiles: %q, %v\n%s", proof, proofErr, output)
				}
				if _, err := os.Stat(filepath.Join(installDir, ".manifest.json")); err != nil {
					t.Fatal(err)
				}
				scriptName := "run.sh"
				if runtime.GOOS == "windows" {
					scriptName = "run.bat"
				}
				script, err := os.ReadFile(filepath.Join(installDir, scriptName))
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(script), "nogui") {
					t.Fatalf("startup script missing nogui: %s", script)
				}
				args, err := os.ReadFile(filepath.Join(installDir, "user_jvm_args.txt"))
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(args), "-Xmx1024M") {
					t.Fatalf("memory configuration missing: %s", args)
				}
			} else {
				if !os.IsNotExist(proofErr) {
					t.Fatalf("failed installation produced proof: %q, %v", proof, proofErr)
				}
				if _, err := os.Stat(filepath.Join(installDir, ".manifest.json")); !os.IsNotExist(err) {
					t.Fatalf("failed installation wrote manifest: %v", err)
				}
			}
			leftovers, err := filepath.Glob(filepath.Join(installDir, ".neoforge-patched-*.jar"))
			if err != nil || len(leftovers) != 0 {
				t.Fatalf("temporary JARs remain: %v, %v", leftovers, err)
			}
		})
	}
}

// TestNeoForgeHotfixProcess runs main with normal install flags and mocked HTTP.
// Preconditions: the parent provides fixture input, scenario and destination.
// Postconditions: main invokes an actual java -jar --installServer installation.
// Invariant: no production service is contacted; missing fixture values fail explicitly.
func TestNeoForgeHotfixProcess(t *testing.T) {
	scenario := os.Getenv("FTB_NEOFORGE_SCENARIO")
	if scenario == "" {
		return
	}
	installDir, input := os.Getenv("FTB_E2E_INSTALL"), os.Getenv("FTB_E2E_INPUT")
	if installDir == "" || input == "" {
		t.Fatal("installation directory and input JAR are required")
	}
	payload, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	loaderScenario := "neoforge"
	if scenario == "before-split" {
		loaderScenario = "neoforge-before-split"
	}
	fixture := &e2eTransport{scenario: loaderScenario, installer: payload}
	http.DefaultClient.Transport = fixture
	util.ReqClient.GetClient().Transport = fixture
	flag.CommandLine = flag.NewFlagSet("serverinstaller", flag.ExitOnError)
	os.Args = []string{"serverinstaller", "-pack", "1", "-version", "1", "-auto", "-no-java", "-dir", installDir}
	main()
}

func e2eJDK(t *testing.T, tool string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, tool, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s failed: %v\n%s", tool, err, output)
	}
}

// neoForgeFixtureJAR returns deterministic JAR bytes for a declared test scenario.
// Preconditions: class is the compiled fixture entry; scenario is parent-controlled.
// Postconditions: the fixture isolates profile errors from JVM and unrelated content.
// Invariant: no archive is extracted; archive-writing errors fail the test.
func neoForgeFixtureJAR(t *testing.T, class []byte, scenario string) []byte {
	t.Helper()
	if scenario == "corrupt" {
		return []byte("not a zip archive")
	}
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	profile := `{"url":"https://maven.neoforged.net/releases/net/neoforged/neoforge/fixture.jar","sha1":"unchanged-sha1"}`
	if scenario == "already-patched" || scenario == "signed-already-patched" {
		profile = strings.ReplaceAll(profile, "maven.neoforged.net", "neoforged.forgecdn.net")
	}
	for _, entry := range []struct {
		name string
		data []byte
	}{
		{"META-INF/MANIFEST.MF", []byte("Manifest-Version: 1.0\r\nMain-Class: InstallerFixture\r\n\r\n")},
		{"InstallerFixture.class", class},
		{"install_profile.json", []byte(profile)},
		{"version.json", []byte(profile)},
		{"data/unchanged.txt", []byte("unrelated maven.neoforged.net content")},
	} {
		if scenario == "missing" && entry.name == "version.json" {
			continue
		}
		if scenario == "invalid-json" && entry.name == "version.json" {
			entry.data = []byte("{")
		}
		if scenario == "null-json" && entry.name == "version.json" {
			entry.data = []byte("null")
		}
		if scenario == "array-json" && entry.name == "version.json" {
			entry.data = []byte("[]")
		}
		file, err := writer.Create(entry.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if scenario == "duplicate" {
		file, err := writer.Create("version.json")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(file, profile); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

const neoForgeJavaFixture = `import java.nio.file.*;
import java.io.*;
import java.util.*;
public final class InstallerFixture {
    // Requires the CLI's server-install invocation; rejects unchanged profiles.
    public static void main(String[] args) throws Exception {
        if (!Arrays.equals(args, new String[]{"--installServer"})) throw new IllegalArgumentException("wrong installer arguments");
        for (String name : new String[]{"install_profile.json", "version.json"}) {
            String json = read(name);
            if (!json.contains("https://neoforged.forgecdn.net/releases/net/neoforged/neoforge/fixture.jar") || json.contains("maven.neoforged.net") || !json.contains("unchanged-sha1")) throw new IllegalStateException("unpatched " + name);
        }
        if (!read("data/unchanged.txt").equals("unrelated maven.neoforged.net content")) throw new IllegalStateException("unrelated content changed");
        if (System.getenv("FTB_NEOFORGE_SCENARIO").equals("signed") || System.getenv("FTB_NEOFORGE_SCENARIO").equals("before-split") || System.getenv("FTB_NEOFORGE_SCENARIO").equals("java-failed")) {
            for (String name : new String[]{"data/", "META-INF/"}) {
                if (!read(name).isEmpty()) throw new IllegalStateException("directory not empty: " + name);
            }
        }
        if (System.getenv("FTB_NEOFORGE_SCENARIO").equals("java-failed")) System.exit(23);
        Files.write(Paths.get("user_jvm_args.txt"), "# fixture\n".getBytes("UTF-8"));
        Files.write(Paths.get("run.bat"), "java @user_jvm_args.txt %*\n".getBytes("UTF-8"));
        Files.write(Paths.get("run.sh"), "#!/bin/sh\njava @user_jvm_args.txt \"$@\"\n".getBytes("UTF-8"));
        Files.write(Paths.get("fixture-installed.txt"), "mirror profiles verified".getBytes("UTF-8"));
    }
    private static String read(String name) throws Exception {
        try (InputStream input = InstallerFixture.class.getResourceAsStream("/" + name); ByteArrayOutputStream output = new ByteArrayOutputStream()) {
            if (input == null) throw new FileNotFoundException(name);
            byte[] buffer = new byte[4096]; int count;
            while ((count = input.read(buffer)) != -1) output.write(buffer, 0, count);
            return new String(output.toByteArray(), "UTF-8");
        }
    }
}
// Produces actual Java ZIP directory entries; input is a disposable fixture JAR.
// The source is replaced only after the rewritten archive has closed successfully.
final class DirectoryFixture {
    public static void main(String[] args) throws Exception {
        if (args.length != 1) throw new IllegalArgumentException("fixture JAR required");
        Path input = Paths.get(args[0]);
        Path output = input.resolveSibling("directories.jar");
        try (java.util.zip.ZipInputStream reader = new java.util.zip.ZipInputStream(Files.newInputStream(input));
             java.util.zip.ZipOutputStream writer = new java.util.zip.ZipOutputStream(Files.newOutputStream(output))) {
            byte[] buffer = new byte[4096];
            java.util.zip.ZipEntry entry;
            while ((entry = reader.getNextEntry()) != null) {
                writer.putNextEntry(new java.util.zip.ZipEntry(entry.getName()));
                int count;
                while ((count = reader.read(buffer)) != -1) writer.write(buffer, 0, count);
                writer.closeEntry();
            }
            writer.putNextEntry(new java.util.zip.ZipEntry("data/"));
            writer.closeEntry();
            java.util.zip.ZipEntry directory = new java.util.zip.ZipEntry("META-INF/");
            directory.setMethod(java.util.zip.ZipEntry.STORED);
            directory.setSize(0);
            directory.setCrc(0);
            writer.putNextEntry(directory);
            writer.closeEntry();
        }
        Files.move(output, input, StandardCopyOption.REPLACE_EXISTING);
    }
}
`
