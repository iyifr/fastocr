#!/usr/bin/env bash
set -euo pipefail

MODELS_DIR="${MODELS_DIR:-/app/models}"

echo "[entrypoint] ensuring OCR models in $MODELS_DIR..."
/app/scripts/extract_models.sh "$MODELS_DIR"
echo "[entrypoint] models ready in $MODELS_DIR"

if [ "$#" -eq 0 ]; then
  set -- \
    --addr "${SSP_ADDR:-:8000}" \
    --models "${SSP_MODELS_DIR:-/app/models}" \
    --model-set "${OCR_MODEL_SET:-auto}" \
    --threads "${ONNX_THREADS:-1}" \
    --ocr-pool-size "${OCR_POOL_SIZE:-0}" \
    --concurrency "${SSP_CONCURRENCY:-32}"
fi

echo "[entrypoint] starting ssp-scan-go $*"
exec /app/ssp-scan-go "$@"
