# /// script
# requires-python = ">=3.12"
# dependencies = ["pyyaml>=6,<7"]
# ///
"""Run the manual workflow's scripts with real files and a simulated GitHub API.

Contract: Node and Go are available; run from the repository root with
`uv run .github/tests/manual_release_e2e.py`. No remote resources are modified.
The workflow entry, version validation, build, checksums and publication must
agree on the selected commit and version. Missing workflow support fails.
"""

import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import tempfile
import unittest

import yaml


ROOT = Path(__file__).resolve().parents[2]
WORKFLOW = ROOT / ".github/workflows/manual-release.yml"
TARGET_OS = {"Windows": "windows", "Linux": "linux", "Darwin": "darwin"}[platform.system()]
TARGET_ARCH = {"amd64": "amd64", "x86_64": "amd64", "arm64": "arm64", "aarch64": "arm64"}[platform.machine().lower()]
HARNESS = r"""
const fs = require('node:fs');
const config = JSON.parse(fs.readFileSync(0, 'utf8'));
const calls = [];
const outputs = {};
const context = {repo: {owner: 'fixture', repo: 'installer'}, sha: 'a'.repeat(40)};
const github = {rest: {
  git: {getRef: async () => {
    if (config.existingTag) return {data: {}};
    throw Object.assign(new Error('Not Found'), {status: 404});
  }},
  repos: {
    getReleaseByTag: async () => {
      throw Object.assign(new Error('Not Found'), {status: 404});
    },
    createRelease: async args => {calls.push(['create', args]); return {data: {id: 1, html_url: 'fixture'}};},
    uploadReleaseAsset: async args => {calls.push(['upload', {name: args.name, bytes: args.data.length}]);},
    updateRelease: async args => {calls.push(['publish', args]);}
  }
}};
const core = {
  setOutput: (name, value) => {
    outputs[name] = value;
    if (name === 'tag') process.env.RELEASE_TAG = value;
    if (name === 'prerelease') process.env.RELEASE_PRERELEASE = value;
  },
  summary: {addHeading() {return this;}, addLink() {return this;}, async write() {}}
};
const exec = {exec: async (command, args, options) => {
  const result = require('node:child_process').spawnSync(command, args, {
    stdio: 'inherit', env: {...process.env, ...options?.env}
  });
  if (result.error) throw result.error;
  if (result.status !== 0) throw new Error(`${command} exited ${result.status}`);
}};
(async () => {
  for (const script of config.scripts) {
    const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor;
    await new AsyncFunction('github', 'context', 'core', 'exec', 'require', script)(
      github, context, core, exec, require
    );
  }
  console.log(JSON.stringify({outputs, calls}));
})().catch(error => {console.error(error.message); process.exitCode = 1;});
"""


class ManualReleaseE2E(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        """Require a readable workflow; expose its actual executable steps."""
        cls.workflow = yaml.load(WORKFLOW.read_text(encoding="utf-8"), Loader=yaml.BaseLoader)

    def script(self, job, step):
        """Return the selected workflow entry; missing entries fail explicitly."""
        steps = self.workflow["jobs"][job]["steps"]
        return next(item["with"]["script"] for item in steps if item.get("id") == step)

    def invoke(self, scripts, version, *, cwd=ROOT, existing_tag=False):
        """Execute workflow entries; capture failures and prohibit remote API calls."""
        env = os.environ | {
            "INPUT_VERSION": version, "RELEASE_TAG": version if version.startswith("v") else "v" + version,
            "RELEASE_PRERELEASE": str("-" in version.partition("+")[0]).lower(),
            "GOOS": TARGET_OS, "GOARCH": TARGET_ARCH, "CGO_ENABLED": "0",
        }
        return subprocess.run(
            ["node", "-e", HARNESS], input=json.dumps({"scripts": scripts, "existingTag": existing_tag}),
            text=True, capture_output=True, cwd=cwd, env=env, timeout=180,
        )

    def test_invalid_versions_and_existing_tags_fail(self):
        """Invalid or duplicate input must fail before publication."""
        script = self.script("prepare", "version")
        for version in ("", "1.2", "01.2.3", "1.2.3-01", "1.2.3;echo bad", "1.2.3\n"):
            with self.subTest(version=version):
                self.assertNotEqual(self.invoke([script], version).returncode, 0)
        self.assertNotEqual(self.invoke([script], "1.2.3", existing_tag=True).returncode, 0)

    def test_stable_and_prerelease_versions(self):
        """Accepted versions must return the canonical tag and release classification."""
        for version, tag, prerelease in (("1.2.3", "v1.2.3", "false"), ("v1.2.3-cn.1", "v1.2.3-cn.1", "true")):
            with self.subTest(version=version):
                result = self.invoke([self.script("prepare", "version")], version)
                self.assertEqual(result.returncode, 0, result.stderr)
                outputs = json.loads(result.stdout)["outputs"]
                self.assertEqual(outputs, {"tag": tag, "prerelease": prerelease})

    def test_dispatch_to_build_and_draft_publication(self):
        """Require Node, Go and writable fixtures; exercise actual workflow scripts.

        The selected version and commit must reach a runnable native build.
        Publication must upload sixteen assets before making the draft public.
        API calls remain simulated; build or protocol violations fail this test.
        """
        self.assertIn("version", self.workflow["on"]["workflow_dispatch"]["inputs"])
        fixture_parent = ROOT / "out" / "manual-release-e2e"
        fixture_parent.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=fixture_parent) as directory:
            workspace = Path(directory)
            for source in ROOT.iterdir():
                if source.name in {".git", "out"}:
                    continue
                target = workspace / source.name
                if source.is_dir():
                    shutil.copytree(source, target)
                else:
                    shutil.copy2(source, target)
            build = self.invoke([self.script("prepare", "version"), self.script("build", "binary")], "1.2.3", cwd=workspace)
            self.assertEqual(build.returncode, 0, build.stderr)
            suffix = ".exe" if TARGET_OS == "windows" else ""
            binary = workspace / f"out/ftb-server-{TARGET_OS}-{TARGET_ARCH}{suffix}"
            help_result = subprocess.run([str(binary), "-h"], capture_output=True, timeout=30)
            self.assertEqual(help_result.returncode, 0)
            startup = subprocess.run(
                [str(binary), "-pack", "1", "-version", "1", "-provider", "fixture", "-no-colours"],
                cwd=workspace, capture_output=True, timeout=30,
                env=os.environ | {"HTTP_PROXY": "http://127.0.0.1:1", "HTTPS_PROXY": "http://127.0.0.1:1", "NO_PROXY": ""},
            )
            self.assertNotEqual(startup.returncode, 0)
            self.assertIn(b"Server installer version: v1.2.3(aaaaaa)", startup.stdout + startup.stderr)
            release = workspace / "release"
            release.mkdir()
            for goos in ("windows", "linux", "darwin", "freebsd"):
                for arch in ("amd64", "arm64"):
                    name = f"ftb-server-{goos}-{arch}" + (".exe" if goos == "windows" else "")
                    (release / name).write_bytes(binary.read_bytes() if name == binary.name else b"fixture binary")
            publish = self.invoke([self.script("release", "publish")], "1.2.3", cwd=workspace)
            self.assertEqual(publish.returncode, 0, publish.stderr)
            calls = json.loads(publish.stdout)["calls"]
            self.assertEqual(calls[0][0], "create")
            self.assertTrue(calls[0][1]["draft"])
            self.assertEqual(calls[0][1]["target_commitish"], "a" * 40)
            self.assertEqual(calls[0][1]["tag_name"], "v1.2.3")
            self.assertEqual(sum(call[0] == "upload" for call in calls), 16)
            self.assertEqual(calls[-1], ["publish", {"owner": "fixture", "repo": "installer", "release_id": 1, "draft": False}])


if __name__ == "__main__":
    unittest.main()
