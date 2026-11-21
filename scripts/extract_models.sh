#!/usr/bin/env bash
# Extract bundled OCR models into the runtime models directory (offline).
#
# Usage: ./scripts/extract_models.sh [models_dir]

set -euo pipefail

MODELS_DIR="${1:-/app/models}"
BUNDLE="${MODELS_BUNDLE:-/app/bundled/ocr-models.tar.gz}"

# ELF e_machine at offset 18: 62 = EM_X86_64, 183 = EM_AARCH64.
elf_machine() {
    od -An -t u2 -N 2 -j 18 "$1" 2>/dev/null | tr -d ' '
}

ort_lib_matches_host() {
    local lib="$1"
    [ -f "$lib" ] || return 1
    local machine
    machine="$(elf_machine "$lib")"
    case "$(uname -m)" in
        x86_64) [ "$machine" = "62" ] ;;
        aarch64|arm64) [ "$machine" = "183" ] ;;
        *) return 0 ;;
    esac
}

models_ready() {
    [ -f "$MODELS_DIR/.ort_version" ] \
        && [ -f "$MODELS_DIR/libonnxruntime.so" ] \
        && [ -f "$MODELS_DIR/ppocrv5/det.onnx" ] \
        && [ -f "$MODELS_DIR/ppocrv5/rec.onnx" ] \
        && [ -f "$MODELS_DIR/ppocrv5/dict.txt" ]
}

if models_ready && ort_lib_matches_host "$MODELS_DIR/libonnxruntime.so"; then
    echo "[extract] models already present in $MODELS_DIR"
    exit 0
fi

if [ ! -f "$BUNDLE" ]; then
    echo "ERROR: model bundle missing: $BUNDLE" >&2
    exit 1
fi

mkdir -p "$MODELS_DIR"
if models_ready; then
    echo "[extract] replacing wrong-arch ONNX Runtime in $MODELS_DIR"
    tar -xzf "$BUNDLE" -C "$MODELS_DIR" ./libonnxruntime.so
else
    echo "[extract] unpacking $BUNDLE -> $MODELS_DIR"
    tar -xzf "$BUNDLE" -C "$MODELS_DIR"
fi
chmod +x "$MODELS_DIR/libonnxruntime.so" 2>/dev/null || true

if ! models_ready; then
    echo "ERROR: model bundle incomplete after extract" >&2
    exit 1
fi

if ! ort_lib_matches_host "$MODELS_DIR/libonnxruntime.so"; then
    echo "ERROR: $MODELS_DIR/libonnxruntime.so does not match host architecture $(uname -m)" >&2
    exit 1
fi

echo "[extract] models ready in $MODELS_DIR"
