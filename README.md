# FTB Server Installer

Todo: Write a project description

## Usage

This usage guide assumes that the server installed is named `serverinstaller.exe`, the installer downloaded may have a different name such as `ftb-server-windows-amd64.exe` or `serverinstaller_<pack_id>_<version_id>.exe`.

### Windows

You can either double-click on the installer to run it, or you can run it from the command line.

To run from the command line, open a command prompt and navigate to the directory where the installer is located. You can then run the installer with the following command:

```cmd
.\serverinstaller.exe -pack <pack_id> -version <version_id>
```

### MacOS/Linux

Open up a terminal and navigate to the directory where the installer is located. You can then run the installer with the following command:

```cmd
./serverinstaller -pack <pack_id> -version <version_id>
```

### Flags

| Flag              | Default | Description                                                                                                         |
|-------------------|---------|---------------------------------------------------------------------------------------------------------------------|
| `-dir`            | `./`    | Directory to install the server files in (Defaults to current directory)                                            |
| `-auto`           | `false` | Doesn't ask questions, just runs the installer                                                                      |
| `-pack`           |         | The ID of the modpack you would like to install                                                                     |
| `-version`        |         | ID of the modpack version you would like to install, if not set, latest stable release will be selected             |
| `-latest`         | `false` | If the version id is not set, and this flag is used, it will get the latest stable, beta or alpha version available |
| `-validate`       | `false` | Validates the modpack files after they have been downloaded and installed                                           |
| `-provider`       | `ftb`   | Sets the modpack provider (ftb is the only provider at the moment)                                                  |
| `-force`          |         | Only works when -auto is used, will force the installer to continue upon warnings                                   |
| `-threads`        | `4`     | Number of concurrent download threads                                                                               |
| `-apikey`         |         | API key for accessing private modpacks                                                                              |
| `-skip-modloader` | `false` | If set, installer will skip running the modloader installer                                                         |
| `-no-java`        | `false` | If set, installer wont download a copy of java                                                                      |
| `-no-colours`     | `false` | Removes the colour formatting from the console output                                                               |
| `-verbose`        | `false` | Enables debug logging                                                                                               |
| `-timeout`        | `5m`    | File download timeout in seconds, example: 30s, 1m, 5m                                                              |

## Looking for a Modded Minecraft Server? `Ad`

[![Promotion](https://cdn.feed-the-beast.com/assets/promo/ftb-bh-promo-large.png)](https://bisecthosting.com/ftb)

## Download mirrors

The installer automatically tries supported BMCLAPI URLs first, then MCIM URLs,
then the original URLs (including the modpack provider's fallback URLs). No extra
flags are required. A failed request or checksum verification tries the next URL.
If every source fails, file downloads retry the source list up to three times.

| Mirror | Supported requests |
|--------|--------------------|
| BMCLAPI (preferred) | Minecraft version metadata, server JARs, assets, libraries and Log4j patches; Forge availability checks and installer files; NeoForge installer files; Fabric metadata and installer files |
| MCIM | Modrinth files (`cdn.modrinth.com`) and CurseForge files (`edge.forgecdn.net`) |

`mediafilez.forgecdn.net` remains unchanged, as required by MCIM's documentation.
FTB API requests and Adoptium Java downloads retain their original URLs. Downloads
performed inside the external Forge or Fabric Java installers use those
installers' own network settings.

### NeoForge installer hotfix

Before running a NeoForge server installer, this program automatically applies the
[MCMod forum workaround](https://bbs.mcmod.cn/forum.php?mod=viewthread&action=printable&tid=22099)
to a temporary copy of its JAR. No additional flags or archive tools are required.
Both NeoForge Maven coordinate formats, before and after Minecraft 1.20.2, use
this installation path.

- In `install_profile.json` and `version.json`, every literal
  `maven.neoforged.net` is replaced with `neoforged.forgecdn.net`.
- Maven paths, dependency hashes, the startup manifest and unrelated entries
  remain unchanged. Profiles that already use the mirror are supported.
- Modifying signed profiles invalidates JAR signatures. The execution copy drops
  top-level signature files from `META-INF` when profile bytes change. The
  original downloaded JAR is retained with its original contents and signatures.
- Java runs the prepared copy with `--installServer`. The temporary JAR is removed
  after success or failure. Missing or duplicate profiles, invalid JSON, invalid
  archives and file errors stop installation with an explicit error.
- `-skip-modloader` skips this preparation together with installer execution.

The outer installer download still uses the existing BMCLAPI-first source list.
The hotfix redirects NeoForge Maven URLs inside the two profiles. Minecraft,
Java and other services retain their existing download behavior. Successful
installation still requires those services and the CDN to be reachable.

To run the CLI regression tests, install Go and a JDK with `java`, `javac`,
`keytool` and `jarsigner` on `PATH`, then run:

```console
go test ./...
```

`TestNeoForgeHotfix` uses mocked HTTP and a real JVM with a locally generated,
signed installer fixture. It verifies profile replacement, unchanged dependency
hashes and unrelated content, both Maven coordinate formats, startup output,
original-JAR retention and failure cleanup. It reports a skip when JDK tools are
missing. This test does not verify live CDN availability or a full NeoForge
server installation over the network.

## Thanks

- [BMCLAPI](https://bmclapidoc.bangbang93.com/) is the preferred mirror for supported Minecraft and mod-loader downloads.
- [MCIMirror](https://www.mcimirror.top/) provides the Modrinth and CurseForge file mirrors.

## 自定义版本发布

将本次改动推送到 GitHub 的默认分支后，打开 **Actions → Manual Release → Run workflow**。
选择需要发布的分支，在 `version` 中填写安装器版本号，然后运行工作流。

| 输入示例 | 发布标签 | 发布类型 |
|----------|----------|----------|
| `1.2.3` | `v1.2.3` | 正式版本 |
| `v1.2.3` | `v1.2.3` | 正式版本 |
| `1.2.3-cn.1` | `v1.2.3-cn.1` | 预发布版本 |

版本号使用 SemVer 格式，支持可选的 `v` 前缀、预发布后缀和构建元数据。
这个版本号属于安装器，与安装命令中的整合包 `-version` 参数分别使用。
已有标签或 Release 会导致工作流失败，需要填写新的版本号。

工作流测试通过后，会构建 Windows、Linux、macOS、FreeBSD 的 amd64 和 arm64 安装器。
每个安装器内嵌发布标签和本次构建的提交编号。
GitHub Release 包含八个安装器与各自的 `.sha256` 文件。
`.sha256` 文件包含对应安装器的 SHA256 十六进制摘要。

这些安装器没有数字签名。
流程使用仓库自带的 `GITHUB_TOKEN`，发布任务需要 `contents: write` 权限。
`CF_API_KEY` 是可选的仓库 Secret，用于内嵌 CurseForge API 密钥。
流程先创建 Release 草稿，上传全部文件后公开发布。
上传失败会保留草稿，后续需要处理草稿或选择新的版本号。

本地验证发布流程需要 Go、Node.js 和 uv：

```console
uv run .github/tests/manual_release_e2e.py
```

测试执行工作流中的版本校验、原生平台构建和发布脚本。
测试通过模拟 GitHub API 验证发布行为。
