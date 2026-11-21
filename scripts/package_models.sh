#!/usr/bin/env bash
# Package ONNX OCR models + Linux ONNX Runtime into a tarball for Docker.
#
# Defaults to linux/amd64 ONNX Runtime (PACKAGE_ARCH=amd64). Do not package on
# Apple Silicon without that default — uname -m would ship an aarch64 .so.
#
# Run locally after download_models.sh, then commit bundled/ocr-models.tar.gz:
#   ./scripts/download_models.sh ./models
#   ./scripts/package_models.sh
#
# Runtime containers extract the archive offline — no network at pod start.
#
# Layout inside the archive matches models/ after download_models.sh:
#   ppocrv5/{det,rec}.onnx dict.txt
#   ppocrv4/det.onnx en_dict.txt  (hybrid: lightweight v3 det)
#   det.onnx -> ppocrv4/det.onnx
#   rec.onnx -> ppocrv5/rec.onnx
#   en_dict.txt -> ppocrv5/dict.txt
#   libonnxruntime.so  .ort_version
#
# Usage: ./scripts/package_models.sh [output_tar] [source_models_dir]

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUTPUT="${1:-$ROOT/bundled/ocr-models.tar.gz}"
SRC="${2:-$ROOT/models}"
ORT_VERSION="1.20.0"

if [ ! -d "$SRC/ppocrv5" ]; then
    echo "ERROR: missing $SRC/ppocrv5 — run scripts/download_models.sh first" >&2
    exit 1
fi

for f in det.onnx rec.onnx dict.txt; do
    if [ ! -f "$SRC/ppocrv5/$f" ]; then
        echo "ERROR: missing $SRC/ppocrv5/$f — run scripts/download_models.sh first" >&2
        exit 1
    fi
done

STAGING="$(mktemp -d)"
trap 'rm -rf "$STAGING"' EXIT

mkdir -p "$STAGING/ppocrv5" "$STAGING/ppocrv4"
cp "$SRC/ppocrv5/det.onnx" "$SRC/ppocrv5/rec.onnx" "$SRC/ppocrv5/dict.txt" "$STAGING/ppocrv5/"

if [ -f "$SRC/ppocrv4/det.onnx" ]; then
    cp "$SRC/ppocrv4/det.onnx" "$STAGING/ppocrv4/det.onnx"
elif [ -f "$SRC/det.onnx" ]; then
    cp "$SRC/det.onnx" "$STAGING/ppocrv4/det.onnx"
else
    echo "ERROR: no PP-OCRv3 det.onnx (expected $SRC/ppocrv4/det.onnx or $SRC/det.onnx)" >&2
    exit 1
fi

if [ -f "$SRC/ppocrv4/en_dict.txt" ]; then
    cp "$SRC/ppocrv4/en_dict.txt" "$STAGING/ppocrv4/en_dict.txt"
elif [ -f "$SRC/en_dict.txt" ]; then
    cp "$SRC/en_dict.txt" "$STAGING/ppocrv4/en_dict.txt"
fi

# Docker deploys linux/amd64. Never copy a host-arch .so (Apple Silicon
# packaging previously shipped EM_AARCH64 libonnxruntime.so into the cluster).
# Override with PACKAGE_ARCH=aarch64 only when building a linux/arm64 image.
elf_machine() {
    od -An -t u2 -N 2 -j 18 "$1" 2>/dev/null | tr -d ' '
}

ARCH="${PACKAGE_ARCH:-amd64}"
case "$ARCH" in
  amd64|x86_64|x64)
    ort_arch="x64"
    want_machine="62"
    ;;
  arm64|aarch64)
    ort_arch="aarch64"
    want_machine="183"
    ;;
  *) echo "ERROR: unsupported arch for Linux ORT packaging: $ARCH" >&2; exit 1 ;;
esac

ORT_LIB="$STAGING/libonnxruntime.so"
src_so="$SRC/libonnxruntime.so"
if [ -f "$src_so" ] && [ "$(elf_machine "$src_so")" = "$want_machine" ]; then
  cp "$src_so" "$ORT_LIB"
else
  ORT_URL="https://github.com/microsoft/onnxruntime/releases/download/v${ORT_VERSION}/onnxruntime-linux-${ort_arch}-${ORT_VERSION}.tgz"
  echo "Fetching Linux ONNX Runtime ${ORT_VERSION} (${ort_arch}) for packaging..."
  TMP="$(mktemp -d)"
  curl -fsSL -L --retry 3 -o "$TMP/ort.tgz" "$ORT_URL"
  tar -xzf "$TMP/ort.tgz" -C "$TMP"
  found="$(find "$TMP" -type f -name 'libonnxruntime.so.*' | head -1)"
  if [ -z "$found" ]; then
    echo "ERROR: libonnxruntime.so not found in ONNX Runtime archive" >&2
    exit 1
  fi
  cp "$found" "$ORT_LIB"
  rm -rf "$TMP"
fi

(
  cd "$STAGING"
  ln -sf ppocrv4/det.onnx det.onnx
  ln -sf ppocrv5/rec.onnx rec.onnx
  ln -sf ppocrv5/dict.txt en_dict.txt
)
echo "$ORT_VERSION" > "$STAGING/.ort_version"

mkdir -p "$(dirname "$OUTPUT")"
tar -czf "$OUTPUT" -C "$STAGING" .

echo "[package] wrote $(wc -c < "$OUTPUT") bytes -> $OUTPUT"
for f in ppocrv5/det.onnx ppocrv5/rec.onnx ppocrv4/det.onnx libonnxruntime.so; do
    echo "[package]   $f: $(wc -c < "$STAGING/$f") bytes"
done
