#!/bin/sh
# AirGap-LLM launcher for Linux. Run:  sh start-linux.sh
cd "$(dirname "$0")" || exit 1
case "$(uname -m)" in
  aarch64|arm64) BIN=./AirGap-LLM-linux-arm64 ;;
  *)             BIN=./AirGap-LLM-linux-x64 ;;
esac
# exFAT sticks may be mounted without the executable bit: copy to a temp dir if needed.
if [ ! -x "$BIN" ]; then
  TMP="${TMPDIR:-/tmp}/airgap-llm-$$"; mkdir -p "$TMP" && cp "$BIN" "$TMP/airgap" && chmod +x "$TMP/airgap"
  exec "$TMP/airgap" -root "$(pwd)" -data "$(pwd)/data" "$@"
fi
exec "$BIN" "$@"
