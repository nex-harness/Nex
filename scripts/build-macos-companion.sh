#!/usr/bin/env bash
# Builds the macOS Companion app bundle (Nex.app) from the Swift package in
# clients/macos/NexCompanion and, when available, embeds nex-runner next to the
# app binary so RunnerSupervisor can find it at Contents/MacOS/nex-runner.
#
# Usage: ./scripts/build-macos-companion.sh [--release] [--sign IDENTITY]
#
# Env:
#   CONFIGURATION   debug|release          (default: release)
#   OUT_DIR         output directory        (default: dist/macos)
#   RUNNER_BIN      path to a nex-runner    (default: bin/nex-runner, else built with go)
#   SIGN_IDENTITY   codesign identity       (default: "-" ad-hoc; "none" to skip)
#   VERSION         CFBundleShortVersionString (default: mygo.json version or "dev")
#   BUILD_NUMBER    CFBundleVersion         (default: git short SHA)
#   UNIVERSAL       1 to build arm64+x86_64 (default: host arch only)
#   APP_NAME        bundle name             (default: Nex)
#   NEX_WEB_UI_URL  default web UI URL baked into the app (optional)
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

PACKAGE_DIR="clients/macos/NexCompanion"
OUT_DIR="${OUT_DIR:-dist/macos}"
APP_NAME="${APP_NAME:-Nex}"
CONFIGURATION="${CONFIGURATION:-release}"
SIGN_IDENTITY="${SIGN_IDENTITY:--}"
BUNDLE_ID="${BUNDLE_ID:-com.nexharness.nex.companion}"
UNIVERSAL="${UNIVERSAL:-0}"

SIGN_IDENTITY_OVERRIDE=""

while [ $# -gt 0 ]; do
  case "$1" in
    --release) CONFIGURATION=release ;;
    --debug) CONFIGURATION=debug ;;
    --sign)
      shift
      SIGN_IDENTITY_OVERRIDE="${1:-}"
      ;;
    -h|--help)
      sed -n '2,20p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "error: unknown argument '$1'" >&2
      exit 1
      ;;
  esac
  shift
done

if [ -n "$SIGN_IDENTITY_OVERRIDE" ]; then
  SIGN_IDENTITY="$SIGN_IDENTITY_OVERRIDE"
fi

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "error: the macOS companion app can only be built on macOS" >&2
  exit 1
fi

if ! command -v swift >/dev/null 2>&1; then
  echo "error: swift toolchain not found; install Xcode or the Swift toolchain" >&2
  exit 1
fi

if [ -z "${VERSION:-}" ]; then
  VERSION="$(grep -m1 '"version"' mygo.json 2>/dev/null | sed -E 's/.*"version": *"([^"]*)".*/\1/' || true)"
  VERSION="${VERSION:-dev}"
fi
if [ -z "${BUILD_NUMBER:-}" ]; then
  BUILD_NUMBER="$(git rev-parse --short HEAD 2>/dev/null || echo 1)"
fi

APP_BUNDLE="${OUT_DIR}/${APP_NAME}.app"
CONTENTS="${APP_BUNDLE}/Contents"
MACOS_DIR="${CONTENTS}/MacOS"
RESOURCES_DIR="${CONTENTS}/Resources"

echo "==> Building Swift package (${CONFIGURATION}) in ${PACKAGE_DIR}"
SWIFT_BUILD_ARGS=(-c "$CONFIGURATION" --package-path "$PACKAGE_DIR")
if [ "$UNIVERSAL" = "1" ]; then
  SWIFT_BUILD_ARGS+=(--arch arm64 --arch x86_64)
fi
swift build "${SWIFT_BUILD_ARGS[@]}"

BIN_PATH="$(swift build "${SWIFT_BUILD_ARGS[@]}" --show-bin-path)"
COMPANION_BIN="${BIN_PATH}/NexCompanion"
if [ ! -f "$COMPANION_BIN" ]; then
  echo "error: expected binary at ${COMPANION_BIN}" >&2
  exit 1
fi

echo "==> Assembling ${APP_BUNDLE}"
rm -rf "$APP_BUNDLE"
mkdir -p "$MACOS_DIR" "$RESOURCES_DIR"
cp "$COMPANION_BIN" "${MACOS_DIR}/NexCompanion"

# Embed nex-runner so the supervisor finds Contents/MacOS/nex-runner first.
RUNNER_SOURCE="${RUNNER_BIN:-bin/nex-runner}"
if [ ! -x "$RUNNER_SOURCE" ]; then
  echo "==> ${RUNNER_SOURCE} not found; building nex-runner with go"
  mkdir -p bin
  if CGO_ENABLED=0 go build -trimpath -o "$RUNNER_SOURCE" ./cmd/nex-runner; then
    echo "==> Built nex-runner at ${RUNNER_SOURCE}"
  else
    echo "warning: failed to build nex-runner; the app will fall back to \$NEX_RUNNER_BIN or /usr/local/bin/nex-runner" >&2
    RUNNER_SOURCE=""
  fi
fi
if [ -n "$RUNNER_SOURCE" ] && [ -x "$RUNNER_SOURCE" ]; then
  cp "$RUNNER_SOURCE" "${MACOS_DIR}/nex-runner"
  chmod +x "${MACOS_DIR}/nex-runner"
  echo "==> Embedded nex-runner from ${RUNNER_SOURCE}"
fi

# App icon (shared with the desktop client) when present.
ICON_SOURCE="clients/app/resources/icon.png"
ICON_ENTRY=""
if [ -f "$ICON_SOURCE" ]; then
  cp "$ICON_SOURCE" "${RESOURCES_DIR}/AppIcon.png"
  ICON_ENTRY='  <key>CFBundleIconFile</key>
  <string>AppIcon</string>'
fi

WEB_UI_ENTRY=""
if [ -n "${NEX_WEB_UI_URL:-}" ]; then
  WEB_UI_ENTRY="  <key>NexWebUIURL</key>
  <string>${NEX_WEB_UI_URL}</string>"
fi

echo "==> Writing Info.plist"
cat > "${CONTENTS}/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>en</string>
  <key>CFBundleExecutable</key>
  <string>NexCompanion</string>
  <key>CFBundleIdentifier</key>
  <string>${BUNDLE_ID}</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>${APP_NAME}</string>
  <key>CFBundleDisplayName</key>
  <string>${APP_NAME}</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>${VERSION}</string>
  <key>CFBundleVersion</key>
  <string>${BUILD_NUMBER}</string>
  <key>LSMinimumSystemVersion</key>
  <string>13.0</string>
  <key>LSUIElement</key>
  <true/>
  <key>NSHighResolutionCapable</key>
  <true/>
  <key>NSPrincipalClass</key>
  <string>NSApplication</string>
  <key>NSSupportsAutomaticGraphicsSwitching</key>
  <true/>
  <key>NSHumanReadableCopyright</key>
  <string>© Nex</string>
  <!-- Shown in the Screen Recording / Accessibility consent prompts. -->
  <key>NSScreenCaptureUsageDescription</key>
  <string>Nex.app captures your screen so the Nex agent can see and operate your Mac while Computer Use is active.</string>
  <key>NSAppleEventsUsageDescription</key>
  <string>Nex.app sends input events and reads window titles so the Nex agent can operate your Mac while Computer Use is active.</string>
${ICON_ENTRY}
${WEB_UI_ENTRY}
</dict>
</plist>
PLIST

# Placeholder localizations so the permission prompts render in Chinese too.
mkdir -p "${RESOURCES_DIR}/en.lproj" "${RESOURCES_DIR}/zh-Hans.lproj"
cat > "${RESOURCES_DIR}/en.lproj/InfoPlist.strings" <<'STRINGS'
/* Shown in the Screen Recording consent prompt. */
"NSScreenCaptureUsageDescription" = "Nex.app captures your screen so the Nex agent can see and operate your Mac while Computer Use is active.";
/* Shown in the Accessibility consent prompt. */
"NSAppleEventsUsageDescription" = "Nex.app sends input events so the Nex agent can operate your Mac while Computer Use is active.";
STRINGS
cat > "${RESOURCES_DIR}/zh-Hans.lproj/InfoPlist.strings" <<'STRINGS'
/* Shown in the Screen Recording consent prompt. */
"NSScreenCaptureUsageDescription" = "Nex 在 Computer Use 激活期间需要捕获屏幕，以便智能体查看并操作你的 Mac。";
/* Shown in the Accessibility consent prompt. */
"NSAppleEventsUsageDescription" = "Nex 需要发送输入事件，以便智能体在 Computer Use 激活期间操作你的 Mac。";
STRINGS

printf 'APPL????' > "${CONTENTS}/PkgInfo"

if [ "$SIGN_IDENTITY" != "none" ]; then
  echo "==> Codesigning with identity '${SIGN_IDENTITY}'"
  # Ad-hoc signing keeps the bundle runnable locally; a Developer ID identity
  # (SIGN_IDENTITY="Developer ID Application: ...") is required for release so
  # the Screen Recording / Accessibility grants survive updates.
  codesign --force --deep --options runtime --timestamp=none \
    --sign "$SIGN_IDENTITY" "$APP_BUNDLE" >/dev/null 2>&1 \
    || codesign --force --deep --sign "$SIGN_IDENTITY" "$APP_BUNDLE"
else
  echo "==> Skipping codesign (SIGN_IDENTITY=none)"
fi

if [ "$SIGN_IDENTITY" != "none" ] && ! codesign --verify --verbose=1 "$APP_BUNDLE" >/dev/null 2>&1; then
  echo "error: codesign verification failed for ${APP_BUNDLE}" >&2
  exit 1
fi

echo "==> Built ${APP_BUNDLE} (version ${VERSION}, build ${BUILD_NUMBER})"
du -sh "$APP_BUNDLE" | awk '{print "    size:", $1}'
