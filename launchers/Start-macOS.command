#!/bin/sh
# AirGap-LLM launcher for macOS. Double-click in Finder (first time: right-click → Open).
cd "$(dirname "$0")" || exit 1
case "$(uname -m)" in
  arm64) BIN=./AirGap-LLM-macos-arm64 ;;
  *)     BIN=./AirGap-LLM-macos-x64 ;;
esac
# Files copied from a browser download are quarantined by Gatekeeper; clear it for our own files only.
xattr -dr com.apple.quarantine "$BIN" ./data/engines 2>/dev/null
chmod +x "$BIN" 2>/dev/null
exec "$BIN" "$@"
