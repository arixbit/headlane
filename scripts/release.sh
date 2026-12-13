#!/usr/bin/env bash
# Build Headlane release artifacts for every platform with
# `mygo build` (MyGo beta.11: .app+.dmg on macOS, exe+NSIS
# installer on Windows, tar.gz+deb+rpm+PKGBUILD on Linux) and
# collect them with checksums into dist/release/.
#
# Signing stance (YiYi's decision, same as Xiaomu): no paid
# Apple Developer account, no Windows code-signing certificate.
# macOS builds are ad-hoc signed ("-" in mygo.json) and NOT
# notarized; Windows builds are unsigned. Users click through
# Gatekeeper ("仍要打开" / right-click Open, or
# `xattr -d com.apple.quarantine /Applications/Headlane.app`)
# and SmartScreen ("More info" -> "Run anyway") once. See
# docs/releasing.md. Do not add a Developer ID / certificate
# here without YiYi explicitly reversing that decision.
#
# Usage:
#   scripts/release.sh [VERSION] [PLATFORMS]
#   scripts/release.sh --dry-run [VERSION] [PLATFORMS]
#
# VERSION defaults to mygo.json's version and must match
# internal/version's default unless given explicitly (then it
# overrides both the bundle metadata and the binary via
# MYGO_LDFLAGS, so they cannot disagree).
# PLATFORMS defaults to
#   darwin/universal,windows/amd64,linux/amd64,linux/arm64
#
# Cross-compiling works from any OS (MyGo needs no cgo), but
# some packaging steps need the platform itself and mygo skips
# them with a note: dmg + ad-hoc signing happen on macOS only,
# the NSIS installer on Windows (or where makensis is
# installed). For a full release, run this on the Mac (dmg)
# and on Windows (installer), or accept the zips this script
# makes elsewhere. Nothing here uploads anything.
set -euo pipefail
cd "$(dirname "$0")/.."

dry_run=0
if [ "${1:-}" = "--dry-run" ]; then
  dry_run=1
  shift
fi

json_version=$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' mygo.json | head -1)
version="${1:-$json_version}"
platforms="${2:-darwin/universal,windows/amd64,linux/amd64,linux/arm64}"

case "$version" in
  [0-9]*.[0-9]*.[0-9]*)
    # Reject 1.2.3.4 / 1.2.x / trailing junk the glob lets past.
    if ! printf '%s' "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
      echo "release: version '$version' is not x.y.z" >&2; exit 1
    fi
    ;;
  *) echo "release: version '$version' is not x.y.z" >&2; exit 1 ;;
esac

# Validate the platform list up front (also in --dry-run): a typo
# should fail here, not halfway through mygo build.
known_platforms="darwin/universal darwin/amd64 darwin/arm64 windows/amd64 windows/arm64 linux/amd64 linux/arm64"
seen_platforms=" "
old_ifs=$IFS; IFS=,
for platform in $platforms; do
  case " $known_platforms " in
    *" $platform "*) ;;
    *) echo "release: unknown platform '$platform' (known: $known_platforms)" >&2; exit 1 ;;
  esac
  case "$seen_platforms" in
    *" $platform "*) echo "release: duplicate platform '$platform'" >&2; exit 1 ;;
  esac
  seen_platforms="$seen_platforms$platform "
done
IFS=$old_ifs

# mygo.json and internal/version must agree (a test pins this,
# but a release should not depend on someone having run tests).
source_version=$(sed -n 's/.*Version = "\([^"]*\)".*/\1/p' internal/version/version.go 2>/dev/null | head -1)
if [ -n "$source_version" ] && [ -n "$json_version" ] && [ "$source_version" != "$json_version" ]; then
  echo "release: internal/version default '$source_version' != mygo.json version '$json_version' — bump both" >&2
  exit 1
fi
for field in '"name"' '"identifier"' '"icon"'; do
  grep -q "$field" mygo.json || { echo "release: mygo.json missing $field" >&2; exit 1; }
done

run() {
  echo "+ $*"
  if [ "$dry_run" = 0 ]; then
    "$@"
  fi
}

# The icon PNG is not in the GitHub repo yet (the connector
# cannot push binaries); mygo.json points at it, so fail early
# with the reason instead of deep inside mygo build.
if [ ! -f resources/icon-light.png ]; then
  echo "release: resources/icon-light.png missing." >&2
  echo "  It is archived in ~/workspace/your_files/headlane/ on" >&2
  echo "  YiYi's machine; copy it in (and push it) before releasing." >&2
  [ "$dry_run" = 1 ] || exit 1
fi

# Missing tools are fatal for a real build; a dry run reports
# them as warnings so the plan can still be validated anywhere.
missing_tool() {
  if [ "$dry_run" = 1 ]; then
    echo "release: warning (dry run): $1" >&2
  else
    echo "release: $1" >&2; exit 1
  fi
}
command -v go >/dev/null || missing_tool "go not on PATH"
command -v mygo >/dev/null || missing_tool "mygo CLI not on PATH (go install github.com/egoist/mygo/cmd/mygo@latest, or use ~/go/bin)"
command -v zip >/dev/null || missing_tool "zip not on PATH (needed to zip the .app/exe when dmg/NSIS are skipped)"
if ! command -v sha256sum >/dev/null && ! command -v shasum >/dev/null; then
  missing_tool "neither sha256sum nor shasum on PATH (needed for SHA256SUMS.txt)"
fi

commit=$(git rev-parse --short HEAD 2>/dev/null || echo "")
export CGO_ENABLED=0
# Same version into the binary as into the bundle metadata.
export MYGO_LDFLAGS="-X github.com/arixbit/headlane/internal/version.Version=$version"
if [ -n "$commit" ]; then
  MYGO_LDFLAGS="$MYGO_LDFLAGS -X github.com/arixbit/headlane/internal/version.Commit=$commit"
fi

host_os=$(uname -s)
extra_flags=()
case ",$platforms," in
  *,darwin/*)
    # dmg + ad-hoc signing need macOS; elsewhere ship the .app
    # zipped and say so (sign on the Mac before publishing).
    if [ "$host_os" != "Darwin" ]; then
      extra_flags+=(-skip-dmg)
      echo "release: not on macOS — .app will be unsigned and zipped, no dmg." >&2
      echo "  On the Mac: codesign --force --deep --sign - Headlane.app" >&2
    fi
    ;;
esac
case ",$platforms," in
  *,windows/*)
    if [ "$host_os" != "MINGW"* ] && ! command -v makensis >/dev/null; then
      extra_flags+=(-skip-installer)
      echo "release: no NSIS here — Windows gets a zip, no setup.exe." >&2
    fi
    ;;
esac

# ${arr[@]+...} form: bash 3.2 (macOS system bash) errors on
# expanding an empty array under set -u.
run mygo build -platform "$platforms" -version "$version" ${extra_flags[@]+"${extra_flags[@]}"}

if [ "$dry_run" = 1 ]; then
  echo "release: dry run ok — version $version, platforms $platforms, host $(uname -s)."
  echo "release: would build with the command above, collect dist/release/ + SHA256SUMS.txt, and smoke-test --version. Nothing was built."
  exit 0
fi

# Collect publishable artifacts. mygo writes dist/<os>-<arch>/;
# take the installers/archives, zip the bare .app / exe folders
# when the platform packaging step was skipped, and checksum
# everything that lands in dist/release/.
out=dist/release
rm -rf "$out"
mkdir -p "$out"
shopt -s nullglob
for f in dist/*/*.dmg dist/*/*-setup-*.exe dist/*/*.tar.gz \
         dist/*/*.deb dist/*/*.rpm; do
  cp "$f" "$out/"
done
# PKGBUILDs are per-arch and would overwrite each other.
for f in dist/linux-*/PKGBUILD; do
  arch=$(basename "$(dirname "$f")" | sed 's/^linux-//')
  cp "$f" "$out/PKGBUILD-$arch"
done
for app in dist/darwin*/Headlane.app; do
  # Only zip the .app when there is no dmg carrying it.
  if [ -z "$(find "$out" -maxdepth 1 -name '*.dmg' -print -quit)" ]; then
    (cd "$(dirname "$app")" && zip -qry "$OLDPWD/$out/headlane-$version-macos.zip" Headlane.app)
  fi
done
for exe in dist/windows*/Headlane.exe; do
  if [ -z "$(find "$out" -maxdepth 1 -name '*-setup-*.exe' -print -quit)" ]; then
    (cd "$(dirname "$exe")" && zip -qry "$OLDPWD/$out/headlane-$version-windows-amd64.zip" .)
  fi
done

# Smoke-test the host binary when we built one for this machine:
# --version must agree with the release version.
host_bin="dist/linux-amd64/headlane"
if [ "$host_os" = "Linux" ] && [ -x "$host_bin" ]; then
  got=$("$host_bin" --version)
  case "$got" in
    "headlane $version"*) echo "release: smoke ok: $got" ;;
    *) echo "release: smoke FAILED: '$got' != headlane $version" >&2; exit 1 ;;
  esac
fi

# No empty artifacts, and the checksums must verify against
# what is actually in dist/release/ before anyone uploads it.
for f in "$out"/*; do
  [ -s "$f" ] || { echo "release: artifact $f is empty" >&2; exit 1; }
done
(cd "$out" && sha256sum ./* > SHA256SUMS.txt 2>/dev/null ||
  shasum -a 256 ./* > SHA256SUMS.txt)
if command -v sha256sum >/dev/null; then
  (cd "$out" && sha256sum -c SHA256SUMS.txt >/dev/null) ||
    { echo "release: SHA256SUMS.txt does not verify" >&2; exit 1; }
elif command -v shasum >/dev/null; then
  (cd "$out" && shasum -a 256 -c SHA256SUMS.txt >/dev/null) ||
    { echo "release: SHA256SUMS.txt does not verify" >&2; exit 1; }
fi
echo "release: SHA256SUMS.txt verified."
echo "release: artifacts in $out:"
ls -la "$out"
echo "release: upload these to a GitHub Release tagged v$version (docs/releasing.md). Nothing was uploaded."
