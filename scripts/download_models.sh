#!/usr/bin/env bash
# Download ONNX models for ssp-scan-go OCR.
#
# Layout:
#   models/ppocrv5/   PP-OCRv5 detection + English recognition (default)
#   models/ppocrv4/   Legacy PP-OCRv3 det + PP-OCRv4 rec fallback
#   models/libonnxruntime.{so,dylib}
#
# Usage: ./scripts/download_models.sh [models_dir]

set -euo pipefail

MODELS_DIR="${1:-$(cd "$(dirname "$0")/.." && pwd)/models}"
PPV5_DIR="$MODELS_DIR/ppocrv5"
PPV4_DIR="$MODELS_DIR/ppocrv4"

HF_BASE="https://huggingface.co/monkt/paddleocr-onnx/resolve/main"

mkdir -p "$PPV5_DIR" "$PPV4_DIR"

download_if_missing() {
    local url="$1"
    local dest="$2"
    local min_bytes="${3:-0}"
    if [ -f "$dest" ]; then
        if [ "$min_bytes" -gt 0 ]; then
            local size
            size=$(wc -c < "$dest")
            if [ "$size" -lt "$min_bytes" ]; then
                echo "Incomplete file ($size bytes < $min_bytes min): $dest — re-downloading"
                rm -f "$dest"
            else
                echo "Already exists: $dest"
                return 0
            fi
        else
            echo "Already exists: $dest"
            return 0
        fi
    fi
    echo "Downloading $(basename "$dest")..."
    curl -fsSL -L --retry 3 --retry-delay 2 -o "$dest" "$url"
    if [ "$min_bytes" -gt 0 ]; then
        local size
        size=$(wc -c < "$dest")
        if [ "$size" -lt "$min_bytes" ]; then
            rm -f "$dest"
            echo "ERROR: download incomplete for $dest ($size bytes)" >&2
            return 1
        fi
    fi
    echo "Saved: $dest"
}

# --- PP-OCRv5 (primary) ---
# det.onnx is ~84–88 MB; reject partial downloads from interrupted curls.
download_if_missing "$HF_BASE/detection/v5/det.onnx" "$PPV5_DIR/det.onnx" 80000000
download_if_missing "$HF_BASE/languages/english/rec.onnx" "$PPV5_DIR/rec.onnx" 7000000
download_if_missing "$HF_BASE/languages/english/dict.txt" "$PPV5_DIR/dict.txt" 1000

# Optional checksum log (sizes only; HF assets are versioned by repo commit)
for f in det.onnx rec.onnx dict.txt; do
    if [ -f "$PPV5_DIR/$f" ]; then
        echo "ppocrv5/$f size: $(wc -c < "$PPV5_DIR/$f") bytes"
    fi
done

# --- PP-OCRv3 detection (lightweight; used for hybrid: v3 det + v5 rec) ---
# Pre-converted ONNX from monkt/paddleocr-onnx (~2.3 MB vs ~88 MB v5 server det).
download_if_missing "$HF_BASE/detection/v3/det.onnx" "$PPV4_DIR/det.onnx" 2000000

# --- PP-OCRv4 legacy fallback (optional; non-fatal if the mirror is down) ---
# Wrapped in a subshell so a failed/unreachable legacy download does not abort
# the script before the essential ONNX Runtime library is fetched below.
DICT_URL="https://raw.githubusercontent.com/PaddlePaddle/PaddleOCR/release/2.7/ppocr/utils/en_dict.txt"

(
if [ -f "$PPV4_DIR/det.onnx" ]; then
    echo "PP-OCRv3 det already present: $PPV4_DIR/det.onnx"
elif command -v paddle2onnx &>/dev/null; then
    echo "Downloading PP-OCRv3 detection (paddle2onnx fallback)..."
    DET_DIR="$PPV4_DIR/en_PP-OCRv3_det_infer"
    mkdir -p "$DET_DIR"
    curl -fsSL -L --retry 3 -o "$DET_DIR/inference.tar" \
        "https://paddleocr.bj.bcebos.com/PP-OCRv3/english/en_PP-OCRv3_det_infer.tar"
    tar -xf "$DET_DIR/inference.tar" -C "$DET_DIR"
    paddle2onnx \
        --model_dir "$DET_DIR" \
        --model_filename inference.pdmodel \
        --params_filename inference.pdiparams \
        --save_file "$PPV4_DIR/det.onnx" \
        --opset_version 14
    echo "Legacy detection ONNX: $PPV4_DIR/det.onnx"
else
    echo "WARNING: PP-OCRv3 det.onnx missing and paddle2onnx not available."
fi

if [ ! -f "$PPV4_DIR/det.onnx" ]; then
    echo "WARNING: no PP-OCRv3 det.onnx in $PPV4_DIR"
fi

if [ ! -f "$PPV4_DIR/rec.onnx" ]; then
    echo "Downloading PP-OCRv4 recognition (legacy fallback)..."
    REC_DIR="$PPV4_DIR/en_PP-OCRv4_rec_infer"
    mkdir -p "$REC_DIR"
    curl -fsSL -L --retry 3 -o "$REC_DIR/inference.tar" \
        "https://paddleocr.bj.bcebos.com/PP-OCRv4/english/en_PP-OCRv4_rec_infer.tar"
    tar -xf "$REC_DIR/inference.tar" -C "$REC_DIR"
    if command -v paddle2onnx &>/dev/null; then
        paddle2onnx \
            --model_dir "$REC_DIR" \
            --model_filename inference.pdmodel \
            --params_filename inference.pdiparams \
            --save_file "$PPV4_DIR/rec.onnx" \
            --opset_version 14
        echo "Legacy recognition ONNX: $PPV4_DIR/rec.onnx"
    else
        echo "WARNING: paddle2onnx not found; legacy rec.onnx not created."
    fi
else
    echo "Already exists: $PPV4_DIR/rec.onnx"
fi

download_if_missing "$DICT_URL" "$PPV4_DIR/en_dict.txt"
) || echo "WARNING: optional PP-OCRv4 legacy models skipped (download failed); continuing"

# --- Symlinks at models/ root (auto/hybrid resolution) ---
link_or_copy() {
    local src="$1"
    local dest="$2"
    if [ ! -f "$src" ]; then
        return 0
    fi
    local rel
    rel="$(basename "$(dirname "$src")")/$(basename "$src")"
    ln -sf "$rel" "$dest"
}

# Prefer lightweight v3 det for hybrid; always use v5 rec + dict.
if [ -f "$PPV4_DIR/det.onnx" ]; then
    ln -sf "ppocrv4/det.onnx" "$MODELS_DIR/det.onnx"
    echo "[models] det.onnx -> ppocrv4/det.onnx (PP-OCRv3, hybrid)"
elif [ -f "$PPV5_DIR/det.onnx" ]; then
    ln -sf "ppocrv5/det.onnx" "$MODELS_DIR/det.onnx"
    echo "[models] det.onnx -> ppocrv5/det.onnx (PP-OCRv5)"
fi
link_or_copy "$PPV5_DIR/rec.onnx" "$MODELS_DIR/rec.onnx"
link_or_copy "$PPV5_DIR/dict.txt" "$MODELS_DIR/en_dict.txt"

# --- ONNX Runtime shared library ---
OS="$(uname -s)"
ARCH="$(uname -m)"
ORT_VERSION="1.20.0"

if [ "$OS" = "Darwin" ]; then
    ORT_LIB="$MODELS_DIR/libonnxruntime.dylib"
    ORT_URL="https://github.com/microsoft/onnxruntime/releases/download/v${ORT_VERSION}/onnxruntime-osx-universal2-${ORT_VERSION}.tgz"
elif [ "$OS" = "Linux" ]; then
    ORT_LIB="$MODELS_DIR/libonnxruntime.so"
    if [ "$ARCH" = "aarch64" ]; then
        ORT_URL="https://github.com/microsoft/onnxruntime/releases/download/v${ORT_VERSION}/onnxruntime-linux-aarch64-${ORT_VERSION}.tgz"
    else
        ORT_URL="https://github.com/microsoft/onnxruntime/releases/download/v${ORT_VERSION}/onnxruntime-linux-x64-${ORT_VERSION}.tgz"
    fi
else
    echo "Unsupported OS: $OS"
    exit 1
fi

ORT_VERSION_FILE="$MODELS_DIR/.ort_version"
need_ort=1
if [ -f "$ORT_LIB" ] && [ -f "$ORT_VERSION_FILE" ] && [ "$(cat "$ORT_VERSION_FILE")" = "$ORT_VERSION" ]; then
    need_ort=0
    echo "ONNX Runtime already exists: $ORT_LIB (v${ORT_VERSION})"
fi

if [ "$need_ort" -eq 1 ]; then
    echo "Downloading ONNX Runtime ${ORT_VERSION}..."
    rm -f "$ORT_LIB"
    TMP="$(mktemp -d)"
    curl -fsSL -L --retry 3 -o "$TMP/ort.tgz" "$ORT_URL"
    tar -xzf "$TMP/ort.tgz" -C "$TMP"
    found="$(find "$TMP" -type f -name 'libonnxruntime.so.*' | head -1)"
    if [ -n "$found" ]; then
        cp "$found" "$ORT_LIB"
    fi
    if [ ! -f "$ORT_LIB" ]; then
        echo "ERROR: failed to install ONNX Runtime ${ORT_VERSION}" >&2
        exit 1
    fi
    rm -rf "$TMP"
    echo "$ORT_VERSION" > "$ORT_VERSION_FILE"
    echo "ONNX Runtime saved: $ORT_LIB"
fi

echo ""
echo "[models] download complete"
echo "[models]   primary (PP-OCRv5): $PPV5_DIR"
if [ -f "$PPV4_DIR/det.onnx" ] && [ -f "$PPV4_DIR/rec.onnx" ]; then
    echo "[models]   fallback (PP-OCRv4): $PPV4_DIR"
else
    echo "[models]   fallback (PP-OCRv4): not installed (optional; ppocrv5 is sufficient)"
fi
