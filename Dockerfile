# Multi-stage build for ssp-scan-go OCR service.
# Models ship as bundled/ocr-models.tar.gz (committed to git). Regenerate locally:
#   ./scripts/download_models.sh ./models
#   ./scripts/package_models.sh

FROM gocv/opencv:4.13.0 AS builder

ARG TARGETARCH
ARG GO_VERSION=1.26.11
RUN set -eux; \
    arch="${TARGETARCH:-$(dpkg --print-architecture)}"; \
    case "$arch" in \
      amd64) sha=9849f4e04ee35303714e34fbc3ac8ab44ea3e448a95aa182f91e3b9b79c710ec ;; \
      arm64) sha=6c2f29b458b5add0835f18b776f69c8881a6d88428f1484a6da55755e620757e ;; \
      *) echo "unsupported Go architecture: $arch" >&2; exit 1 ;; \
    esac; \
    curl -fsSL --retry 3 -o /tmp/go.tgz "https://go.dev/dl/go${GO_VERSION}.linux-${arch}.tar.gz"; \
    echo "$sha  /tmp/go.tgz" | sha256sum -c -; \
    rm -rf /usr/local/go; \
    tar -C /usr/local -xzf /tmp/go.tgz; \
    rm /tmp/go.tgz; \
    go version

WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=1 CGO_LDFLAGS="-L/usr/local/lib -ltbb" \
    go build -ldflags="-s -w" -o /ssp-scan-go ./cmd/server

FROM gocv/opencv:4.13.0

RUN rm -rf /usr/local/go /root/go

ARG TARGETARCH
ARG ORT_VERSION=1.20.0

# Base image apt sources are HTTP deb.debian.org; CI often blocks :80 to Fastly.
ENV DEBIAN_FRONTEND=noninteractive
ENV SAL_USE_VCLPLUGIN=svp

RUN set -eux; \
    sed -i 's|http://deb.debian.org|https://deb.debian.org|g' /etc/apt/sources.list.d/debian.sources; \
    apt-get -o Acquire::Retries=5 update; \
    apt-cache show poppler-utils >/dev/null; \
    apt-get install -y --no-install-recommends \
        ca-certificates bash curl tar libgomp1 libstdc++6 \
        poppler-utils libreoffice-impress fonts-liberation; \
    rm -rf /var/lib/apt/lists/*; \
    echo '/usr/local/lib' > /etc/ld.so.conf.d/opencv-local.conf; \
    ldconfig

RUN case "${TARGETARCH:-$(dpkg --print-architecture)}" in \
    amd64) ort_arch="x64" ;; \
    arm64) ort_arch="aarch64" ;; \
    *) echo "unsupported ONNX Runtime architecture: ${TARGETARCH:-$(dpkg --print-architecture)}" >&2; exit 1 ;; \
    esac \
    && tmp="$(mktemp -d)" \
    && curl -fsSL -L --retry 3 \
    -o "$tmp/onnxruntime.tgz" \
    "https://github.com/microsoft/onnxruntime/releases/download/v${ORT_VERSION}/onnxruntime-linux-${ort_arch}-${ORT_VERSION}.tgz" \
    && tar -xzf "$tmp/onnxruntime.tgz" -C "$tmp" \
    && cp -a "$tmp"/onnxruntime-linux-"$ort_arch"-"${ORT_VERSION}"/lib/libonnxruntime.so* /usr/local/lib/ \
    && rm -rf "$tmp" \
    && ldconfig

ENV LD_LIBRARY_PATH=/usr/local/lib

WORKDIR /app

COPY --from=builder /ssp-scan-go /app/ssp-scan-go
COPY bundled/ocr-models.tar.gz /app/bundled/ocr-models.tar.gz
COPY scripts/extract_models.sh /app/scripts/extract_models.sh
COPY scripts/docker-entrypoint.sh /app/scripts/docker-entrypoint.sh
RUN chmod +x /app/scripts/*.sh

ENV ORT_LIB_PATH=/usr/local/lib/libonnxruntime.so
ENV MODELS_DIR=/app/models
ENV MODELS_BUNDLE=/app/bundled/ocr-models.tar.gz
ENV GOMAXPROCS=0

EXPOSE 8000

ENTRYPOINT ["/app/scripts/docker-entrypoint.sh"]
CMD ["--addr", ":8000", "--models", "/app/models", "--model-set", "auto", "--threads", "1", "--ocr-pool-size", "3"]
