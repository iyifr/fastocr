# General OCR performance (2026-11-21)

## Goal

Make round-trip times for `/ocr/general*` predictable, and make repeat uploads fast.

## Baseline: engine

Measured with `TestProfileGeneralOCR` (`internal/ocr/profile_test.go`):
- 34 real images (screenshots, charts, phone photos, WhatsApp images)
- 5 runs per image after one warm-up
- 1 ONNX thread, the same as production
- on an M-series Mac

Fly's own logs give the same numbers for the same image: 399–441 ms against 444 ms locally.

- **Each image is stable from run to run.** p90 is within about 5% of p50 for almost every image.
- **The spread between images comes from content.** Total time ranges from 15 ms (a logo) to 2.0 s (a 43-line WhatsApp photo).
- Detection takes 70–215 ms per image. Recognition dominates the rest.
- Recognition is linear in text-line width (`TestProfileRecWidth`). It costs about 8.9 ms per 100 px of line at 1 thread, and about 5.7 ms at 2 threads. A full-width line (960 px) costs 85 ms.
- Decode is at most 74 ms, for a 6.2 MB JPEG.

| image | boxes | det ms | rec ms | total p50 | total p90 |
|---|---|---|---|---|---|
| 615d9918….png (668 KB) | 5 | 109 | 323 | 444 | 445 |
| WhatsApp 2026-09-08 | 43 | 152 | 1876 | 2036 | 2054 |
| WhatsApp 2026-11-14 | 16 | 181 | 1117 | 1309 | 1335 |
| IMG_4203.JPG (6.2 MB) | 0 | 120 | 0 | 194 | 205 |
| all 34 images | | | | 423 | 837 |

### Rejected: batched recognition

`recognizeBoxesBatched` was 3% slower in total: 11.9 s against 11.5 s summed over the image medians. It also changed the text on 22 of 34 images, because of width-bucket padding. It stays unused.

## Baseline: network

Round trips with an invalid key, from a home connection to lhr. The 401 is only sent after the whole body has been read, so this is pure upload and proxy cost.

| file | direct to fly.dev | via the Vercel `/api` rewrite |
|---|---|---|
| 668 KB | 0.29–0.32 s (one 0.72 s) | 0.36–0.49 s |
| 3.4 MB | 1.4–4.1 s | 2.5–2.7 s |
| 6.4 MB | 2.7–2.9 s | 6.7–10.3 s |

Upload is the largest and most variable part of the round trip for anything over about 1 MB. The playground sent files through the Vercel rewrite, which added a second hop.

## Changes

1. **Result cache** (`internal/handler/cache.go`).
   - The key is SHA-256 over the cache version, the user id and the image bytes.
   - It is an in-memory LRU, capped at 64 MB, with a 24 h TTL.
   - Only results without an error are stored, and the store runs off the request path.
   - The lookup hash has to be computed before OCR, because it is how a hit is found. It costs 0.1 ms for 140 KB and 3.1 ms for 6.4 MB.
   - Measured locally on the 43-line WhatsApp image: 2.5 s on a miss, 2 ms on a hit, and the body is byte-identical.
2. **CORS on the OCR routes only**, with no credentials. The playground now calls the API directly, skipping the Vercel hop.
3. **`Server-Timing` and `X-Cache` headers.** The playground shows OCR time and network time separately.

## Not changed yet

- **CPU oversubscription on Fly.** The pools hold 2 SIM/general engines and 2 document engines on 2 vCPUs. A general request that runs alongside a document request can run up to 2× slower. This is not measured on Fly yet.
