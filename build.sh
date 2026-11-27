#!/usr/bin/env bash
# Sentry cross-platform release builder.
#
# The default mode builds one target and embeds the already-exported frontend.
# `./build.sh --release` builds and packages all supported desktop/server targets.
#
# Environment variables:
#   SENTRY_TARGET_OS=linux             One target OS in single-target mode.
#   SENTRY_TARGET_ARCH=amd64           One target arch in single-target mode.
#   SENTRY_TARGETS=linux/amd64,...     Comma-separated targets for multi-target mode.
#   SENTRY_BUILD_VERSION=v0.3.3        Version embedded in the binary and archive name.
#   SENTRY_OUTPUT=/path/to/sentry       Explicit binary path in single-target mode.
#   SENTRY_OUTPUT_DIR=dist             Directory for default binary paths.
#   SENTRY_PACKAGE=1                   Create a zip archive for each target.
#   SENTRY_PACKAGE_DIR=dist            Directory for release archives.
#   SENTRY_COMPRESS=off                UPX mode: off, auto, or required.
#   SENTRY_UPX_ARGS="--best --lzma"    Arguments passed to UPX.
#   SENTRY_SKIP_FRONTEND=1             Reuse server/webui/dist (for CI artifact builds).
#   SENTRY_SKIP_NPM_CI=1               Skip npm ci while rebuilding the frontend.
#   SENTRY_GOSUMDB=sum.golang.org      Go checksum database.
set -euo pipefail

cd "$(cd "$(dirname "$0")" && pwd)"

info() { printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok() { printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn() { printf '\033[33m[!]\033[0m %s\n' "$*" >&2; }
die() { printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
Usage:
  ./build.sh                         build for the current OS and arch
  ./build.sh --target linux/amd64   build one specified target
  ./build.sh --release               build and package all supported targets

Options:
  --release              build the amd64/arm64 targets for Linux, macOS, and Windows and generate zips
  --target OS/ARCH       set a single target, e.g. windows/amd64
  --upx                  force UPX binary compression (may affect compatibility in some Linux environments)
  --no-compress          don't use UPX; only strip with the Go linker and compress the zip
  --help                 show help

The multi-target list can be overridden via SENTRY_TARGETS, e.g.:
  SENTRY_TARGETS=linux/amd64,windows/amd64 ./build.sh --release
EOF
}

RELEASE_TARGETS_DEFAULT="linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64"
SENTRY_RELEASE="${SENTRY_RELEASE:-0}"
SENTRY_COMPRESS="${SENTRY_COMPRESS:-off}"
SENTRY_PACKAGE="${SENTRY_PACKAGE:-0}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --release)
      SENTRY_RELEASE=1
      SENTRY_PACKAGE=1
      shift
      ;;
    --target)
      [ "$#" -ge 2 ] || die "--target requires an OS/ARCH argument"
      target_arg="$2"
      case "$target_arg" in
        */*)
          SENTRY_TARGET_OS="${target_arg%%/*}"
          SENTRY_TARGET_ARCH="${target_arg##*/}"
          SENTRY_TARGETS="$target_arg"
          ;;
        *) die "the target must be OS/ARCH, e.g. linux/amd64" ;;
      esac
      shift 2
      ;;
    --no-compress)
      SENTRY_COMPRESS=0
      shift
      ;;
    --upx)
      SENTRY_COMPRESS=required
      shift
      ;;
    --help|-h)
      usage
      exit 0
      ;;
    *) die "unknown argument: $1 (use --help for usage)" ;;
  esac
done

command -v go >/dev/null 2>&1 || die "Go not found (this project requires Go 1.26 or later)"

SENTRY_GOSUMDB="${SENTRY_GOSUMDB:-sum.golang.org}"
if [ -z "${SENTRY_BUILD_VERSION:-}" ]; then
  if command -v git >/dev/null 2>&1 && git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    SENTRY_BUILD_VERSION="$(git describe --tags --always --dirty)"
  else
    SENTRY_BUILD_VERSION="dev"
  fi
fi
# Release tags are commonly passed as v0.3.3; keep the binary version consistent.
SENTRY_BUILD_VERSION="${SENTRY_BUILD_VERSION#v}"
SENTRY_OUTPUT_DIR="${SENTRY_OUTPUT_DIR:-dist}"
SENTRY_PACKAGE_DIR="${SENTRY_PACKAGE_DIR:-$SENTRY_OUTPUT_DIR}"
SENTRY_UPX_ARGS="${SENTRY_UPX_ARGS:---best --lzma}"

if [ "${SENTRY_RELEASE}" = "1" ]; then
  SENTRY_TARGETS="${SENTRY_TARGETS:-$RELEASE_TARGETS_DEFAULT}"
else
  SENTRY_TARGET_OS="${SENTRY_TARGET_OS:-$(GOSUMDB="$SENTRY_GOSUMDB" go env GOOS)}"
  SENTRY_TARGET_ARCH="${SENTRY_TARGET_ARCH:-$(GOSUMDB="$SENTRY_GOSUMDB" go env GOARCH)}"
  SENTRY_TARGETS="${SENTRY_TARGETS:-${SENTRY_TARGET_OS}/${SENTRY_TARGET_ARCH}}"
fi

if [ "${SENTRY_SKIP_FRONTEND:-0}" = "1" ]; then
  [ -d server/webui/dist ] || die "SENTRY_SKIP_FRONTEND=1 but server/webui/dist does not exist"
else
  command -v npm >/dev/null 2>&1 || die "npm not found (the frontend static build requires Node.js/npm)"
  command -v rsync >/dev/null 2>&1 || die "rsync not found"
  info "building frontend static assets"
  if [ "${SENTRY_SKIP_NPM_CI:-0}" != "1" ]; then
    (cd web && npm ci)
  fi
  (cd web && npm run build:static)
  info "syncing frontend assets to server/webui/dist"
  mkdir -p server/webui/dist
  rsync -a --delete web/out/ server/webui/dist/
fi

compress_binary() {
  binary="$1"
  goos="$2"
  case "$SENTRY_COMPRESS" in
    0|off|false|none)
      info "skipping UPX: $binary"
      return 0
      ;;
    auto|required|true|1) ;;
    *) die "SENTRY_COMPRESS must be off, auto, or required" ;;
  esac

  if ! command -v upx >/dev/null 2>&1; then
    if [ "$SENTRY_COMPRESS" = "required" ]; then
      die "SENTRY_COMPRESS=required but upx not found"
    fi
    warn "upx not found, keeping the linker-compressed result: $binary"
    return 0
  fi

  before=$(wc -c < "$binary" | tr -d ' ')
  upx_args="$SENTRY_UPX_ARGS"
  [ "$goos" = "darwin" ] && upx_args="$upx_args --force-macos"
  # shellcheck disable=SC2086
  if ! upx $upx_args -- "$binary"; then
    if [ "$SENTRY_COMPRESS" = "required" ]; then
      die "UPX compression failed: $binary"
    fi
    warn "UPX doesn't support this target format, keeping the uncompressed binary: $binary"
    return 0
  fi
  after=$(wc -c < "$binary" | tr -d ' ')
  ok "UPX compression done: $binary (${before} -> ${after} bytes)"
}

package_binary() {
  binary="$1"
  goos="$2"
  goarch="$3"
  package_name="sentry-${SENTRY_BUILD_VERSION}-${goos}-${goarch}"
  package_root="${SENTRY_PACKAGE_DIR}/${package_name}"
  archive="${SENTRY_PACKAGE_DIR}/${package_name}.zip"

  command -v zip >/dev/null 2>&1 || die "packaging requires zip"
  rm -rf "$package_root" "$archive"
  mkdir -p "$package_root"
  cp "$binary" "$package_root/"
  # The supervisor start script is the official entry point: the on-page one-click update relies on it to relaunch after the process exits,
  # and if you run the sentry binary directly it won't come back up after an update. Include only the one matching the target OS.
  if [ "$goos" = "windows" ]; then
    cp start.bat "$package_root/"
  else
    cp start.sh "$package_root/"
    chmod +x "$package_root/start.sh"
  fi
  cp -R skills "$package_root/"
  cp config.example.json "$package_root/"
  if [ -f README.md ]; then cp README.md "$package_root/"; fi
  (cd "$SENTRY_PACKAGE_DIR" && zip -q -r -9 "$(basename "$archive")" "$(basename "$package_root")")
  rm -rf "$package_root"
  ok "release archive: $archive"
}

build_target() {
  target="$1"
  case "$target" in
    */*) ;;
    *) die "invalid target: $target (must be OS/ARCH)" ;;
  esac
  goos="${target%%/*}"
  goarch="${target##*/}"
  case "$goos" in
    linux|darwin|windows) ;;
    *) die "unsupported OS: $goos (supported: linux, darwin, windows)" ;;
  esac

  binary_name="sentry"
  [ "$goos" = "windows" ] && binary_name="sentry.exe"
  if [ -n "${SENTRY_OUTPUT:-}" ] && [ "$SENTRY_RELEASE" != "1" ]; then
    output="$SENTRY_OUTPUT"
  else
    output="${SENTRY_OUTPUT_DIR}/sentry-${goos}-${goarch}/${binary_name}"
  fi
  mkdir -p "$(dirname "$output")"

  info "building ${goos}/${goarch}, version ${SENTRY_BUILD_VERSION}"
  GOSUMDB="$SENTRY_GOSUMDB" \
  CGO_ENABLED=0 \
  GOOS="$goos" \
  GOARCH="$goarch" \
  go build \
    -tags embedui \
    -trimpath \
    -ldflags "-s -w -buildid= -X main.version=${SENTRY_BUILD_VERSION}" \
    -o "$output" \
    ./cmd/sentry

  compress_binary "$output" "$goos"
  if command -v file >/dev/null 2>&1; then file "$output"; fi
  if [ "$SENTRY_PACKAGE" = "1" ]; then package_binary "$output" "$goos" "$goarch"; fi
  ok "build done: $output"
}

write_checksums() {
  [ "$SENTRY_PACKAGE" = "1" ] || return 0
  checksum_file="$SENTRY_PACKAGE_DIR/SHA256SUMS"
  if command -v sha256sum >/dev/null 2>&1; then
    (cd "$SENTRY_PACKAGE_DIR" && for archive in *.zip; do sha256sum "$archive"; done > "$(basename "$checksum_file")")
  elif command -v shasum >/dev/null 2>&1; then
    (cd "$SENTRY_PACKAGE_DIR" && for archive in *.zip; do shasum -a 256 "$archive"; done > "$(basename "$checksum_file")")
  else
    warn "neither sha256sum nor shasum found, skipping SHA256SUMS"
    return 0
  fi
  ok "checksum file: $checksum_file"
}

mkdir -p "$SENTRY_OUTPUT_DIR"
if [ "$SENTRY_PACKAGE" = "1" ]; then mkdir -p "$SENTRY_PACKAGE_DIR"; fi

old_ifs="$IFS"
IFS=','
read -r -a targets <<< "$SENTRY_TARGETS"
IFS="$old_ifs"
[ "${#targets[@]}" -gt 0 ] || die "SENTRY_TARGETS must not be empty"
for target in "${targets[@]}"; do
  target="${target//[[:space:]]/}"
  [ -n "$target" ] || continue
  build_target "$target"
done

if [ "$SENTRY_PACKAGE" = "1" ]; then
  write_checksums
  info "release packages generated in: $SENTRY_PACKAGE_DIR"
fi
