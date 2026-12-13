# Releasing Headlane

Headlane packages with `mygo build` (config in `mygo.json`,
wrapper in `scripts/release.sh`). This document is the whole
release procedure; nothing uploads automatically.

## Signing stance (decided, do not relitigate per release)

No paid Apple Developer account and no Windows code-signing
certificate — YiYi's decision, same as Xiaomu. Consequences,
stated plainly to users in the release notes:

- **macOS**: the `.app` is ad-hoc signed (`"-"` in
  `mygo.json`), not notarized. First launch: right-click →
  Open, or 系统设置 → 隐私与安全性 → 「仍要打开」, or
  `xattr -d com.apple.quarantine /Applications/Headlane.app`.
- **Windows**: the exe/installer is unsigned. SmartScreen:
  "More info" → "Run anyway".
- **Linux**: tar.gz + `.deb` + `.rpm` + PKGBUILD, unsigned
  packages (install with the local package manager).

There is therefore **no silent auto-update**. Help → Check for
Updates… (also in Settings) asks GitHub Releases; when the
release carries an asset for the user's platform, **Download
Update** fetches it into `~/Downloads`, verifies its SHA-256
against the release's `SHA256SUMS.txt` (upload it — see below —
or GitHub's asset digest), and shows the path. Nothing is
installed or executed: the user opens the file and installs
over the old copy, clicking through the same first-launch
prompts. That is the honest ceiling of unsigned distribution.

## Version: one number, three places, kept in sync by the script

- `internal/version.Version` — the binary (`--version`, About,
  update check). Default in source; release builds override via
  `MYGO_LDFLAGS=-X …/internal/version.Version=<x.y.z>` plus
  `…Commit=<short hash>`.
- `mygo.json` `version` — bundle/installer metadata default.
  A test (`internal/version`) fails if it drifts from the
  source default.
- `mygo build -version <x.y.z>` — what `scripts/release.sh`
  passes, so metadata and binary always agree even when
  releasing a version that is not the source default.

Release tags are `v<x.y.z>`; the update check compares the
latest release's tag against the running version.

## Cutting a release (YiYi, locally)

Prerequisites: Go 1.27.3+, `mygo` CLI on PATH
(`go install github.com/egoist/mygo/cmd/mygo@latest`),
`resources/icon-light.png` present (1024×1024; it is not in
the GitHub repo yet because binaries cannot be pushed through
the connector — push it once from a local clone), `git` on
PATH at runtime for users (Headlane drives the system git).

```sh
# 0. Validate the plan without building (version/platform
#    checks, mygo.json vs internal/version agreement, missing
#    tools/icon reported, dmg/NSIS skips named):
scripts/release.sh --dry-run

# 1. Bump the version in BOTH places (test enforces the match):
#    mygo.json "version" and internal/version.Version default.
# 2. Full check:
go vet ./... && go test ./...
make crosscheck        # darwin/arm64+amd64, windows/amd64, linux/amd64+arm64 compile

# 3. Build artifacts. Cross-compiling works anywhere, but:
#    - dmg + ad-hoc signing happen only on macOS
#    - the NSIS setup.exe happens only on Windows (or with makensis)
#    So for a complete release run on the Mac, and ideally
#    again on Windows for the installer; elsewhere the script
#    zips the .app / exe folder and says what was skipped.
scripts/release.sh                 # version from mygo.json, all platforms
# or: scripts/release.sh 0.2.0 darwin/universal,linux/amd64

# 4. Artifacts + SHA256SUMS.txt land in dist/release/.
#    Smoke-test each platform you can: headlane --version
#    must print the release version, then open a real repo.

# 5. Tag and publish by hand:
git tag v0.2.0 && git push origin v0.2.0
#    Create the GitHub Release for the tag and upload
#    dist/release/* (including SHA256SUMS.txt). The update
#    check reads releases/latest, so publish (not draft) when
#    it should become visible to installed copies.
```

## What each platform gets

| Platform | Artifact | Notes |
|---|---|---|
| macOS (universal) | `headlane-<ver>.dmg` with `Headlane.app` | Ad-hoc signed, not notarized; dmg only when built on a Mac, else `headlane-<ver>-macos.zip` (unsigned — sign on the Mac: `codesign --force --deep --sign - Headlane.app`) |
| Windows amd64 | `headlane-setup-<ver>-amd64.exe` | NSIS installer, unsigned; without NSIS, `headlane-<ver>-windows-amd64.zip` |
| Linux amd64/arm64 | `headlane-<ver>-linux-<arch>.tar.gz` (with `install.sh`), `headlane_<ver>_<arch>.deb`, `headlane-<ver>-1.<arch>.rpm`, `PKGBUILD` | Native UI: depends on GTK only (`linux.webview: false`), plus `git` at runtime |

## Validating the dmg on the Mac (before publishing)

The dmg is the one artifact only a Mac can produce and check.
After `scripts/release.sh` on the Mac, before uploading:

```sh
# 1. The image mounts and contains exactly the app:
hdiutil verify dist/release/headlane-<ver>.dmg
hdiutil attach dist/release/headlane-<ver>.dmg   # note the /Volumes path
ls /Volumes/Headlane*                            # Headlane.app (+ Applications link if mygo adds one)

# 2. The app inside is ad-hoc signed and universal:
codesign --verify --deep --strict /Volumes/Headlane*/Headlane.app
codesign -dv /Volumes/Headlane*/Headlane.app 2>&1 | grep -E 'Signature|TeamIdentifier'
#    expect Signature=adhoc, TeamIdentifier=not set (no $99 account)
lipo -info /Volumes/Headlane*/Headlane.app/Contents/MacOS/Headlane
#    expect both x86_64 and arm64
/Volumes/Headlane*/Headlane.app/Contents/MacOS/Headlane --version

# 3. First-launch behaviour from a quarantined copy (what users
#    actually hit): copy the app out, re-apply quarantine, open.
cp -R /Volumes/Headlane*/Headlane.app /tmp/
xattr -w com.apple.quarantine "0081;00000000;Safari;" /tmp/Headlane.app
open /tmp/Headlane.app   # Gatekeeper prompt; right-click Open / 仍要打开 must work
hdiutil detach /Volumes/Headlane*
```

If `codesign --verify` fails, re-sign ad-hoc and rebuild the
dmg rather than shipping it: `codesign --force --deep --sign -
Headlane.app`, then re-run the release script. A dmg that was
built off-Mac does not exist — the script zips the unsigned
`.app` instead and says so; never rename that zip to `.dmg`.

Also confirm `SHA256SUMS.txt` is among the uploaded release
assets: the in-app Download Update verifies against it, and
the script already checks it verifies locally before finishing.

## Verification status (keep this honest)

- Compile-verified for darwin/arm64, darwin/amd64,
  windows/amd64, linux/amd64, linux/arm64 (`make crosscheck`,
  `CGO_ENABLED=0`, `-trimpath`).
- The Linux amd64 binary runs headlessly for `--version` /
  `--help` (release script smoke-tests it); the GUI has not
  been run on Linux or Windows.
- macOS `.app`/dmg production and first-launch Gatekeeper
  behavior are unverified until YiYi builds and opens it on
  the Mac. Same for the Windows installer/SmartScreen.
- Update check parsing/comparison is unit-tested against
  canned GitHub responses; no real release exists yet, so the
  live path is unverified until the first release is published.
