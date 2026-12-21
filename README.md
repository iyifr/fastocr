# fastocr

fastocr is an HTTP service that reads text from images and documents. It runs PaddleOCR models through ONNX Runtime from Go, with OpenCV for the image work. There is no Python anywhere in a request.

It does three jobs:

- **General OCR.** Send a photo or a screenshot and get its lines of text back, in reading order.
- **Document OCR.** Send a PDF or a PowerPoint file and get the text of every page.
- **SIM and MiFi labels.** Read the serial number and PUK off a SIM card pack, or the IMEI off a MiFi device.

Callers sign in with a code sent by email, create an API key, and send it as a bearer token. A small dashboard in `web/` does the same in a browser.

## Quick start

You need Docker. The models are in the repo (`bundled/ocr-models.tar.gz`), so nothing is downloaded when the server starts.

```sh
echo "AUTH_SECRET=$(openssl rand -hex 32)" >> .env    # once; .env is git-ignored
docker compose up --build
```

The first build takes several minutes. When the log says `accepting requests`, the API is on http://localhost:8180 and interactive docs are on http://localhost:8180/docs.

Locally, sign-in codes are printed to the log, not emailed. To get an API key:

```sh
curl -s -H 'Content-Type: application/json' -d '{"email":"you@example.com"}' \
  http://localhost:8180/v1/auth/start
docker compose logs ssp-scan-go | grep 'DEV sign-in code'

curl -s -c /tmp/fastocr.cookies -H 'Content-Type: application/json' \
  -d '{"email":"you@example.com","code":"<code from the log>"}' \
  http://localhost:8180/v1/auth/verify
curl -s -b /tmp/fastocr.cookies -H 'Content-Type: application/json' \
  -d '{"name":"local"}' http://localhost:8180/v1/keys      # "secret" is the key
```

Then read an image:

```sh
export FASTOCR_KEY=focr_live_...
curl -s -H "Authorization: Bearer $FASTOCR_KEY" -F file=@testdata/image1.jpeg \
  http://localhost:8180/ocr/general/upload
```

On Apple Silicon the server runs under x86-64 emulation, because the bundled ONNX Runtime is x86-64 only. That is fine for trying the API but not for timing it. [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md) explains how to get real numbers.

## API

| Route | Send | Get back |
|---|---|---|
| `POST /ocr/general` | JSON `{"image": "<base64>"}` | `{"lines": [...], "content_ok": true}` |
| `POST /ocr/general/upload` | multipart field `file` | the same |
| `POST /document/ocr` | multipart field `file`: a PDF or PPTX | `{"pages": [{"page": 1, "lines": [...]}], "content_ok": true}` |
| `POST /ocr` | JSON `{"image": "<base64>", "type": "SIM"}` or `"Mifi"` | `{"sim_serial", "puk"}` or `{"imei"}`, plus `content_ok` |
| `POST /ocr/upload` | multipart fields `file` and `type` | the same |
| `POST /ocr/quality` | JSON `{"image": "<base64>"}` | `quality_ok`, `quality_score`, `issues` |
| `GET /` | | health check |
| `GET /docs` | | Swagger UI. The spec is at `/openapi.json`. |

Every `/ocr*` route and `/document/ocr` needs `Authorization: Bearer <api key>`.

- Limits: a request body can be up to 50 MB. An image gets 10 s and a document gets 60 s.
- General OCR responses include two headers. `Server-Timing` gives the hash time and the OCR time. `X-Cache` says whether the result came from the cache.
- If the same user sends the same image again within 24 hours, the result comes from an in-memory cache.

## Why it's fast

Reading text from a photo takes two models. The first, a detector, looks at the whole image and marks where the text is. The second, a recognizer, reads each marked line, one at a time. Those two models do the real thinking.

Everything else in this service is glue. It opens the image, prepares it for the detector, cuts out each line the detector found, and glues the outputs of the two models together into something meaningful: lines of text, in reading order.

You would expect the thinking to take most of the time. At first it didn't. The glue did.

### One letter at a time

The glue's first job is to hand the detector the photo in a form it can read. The image lives inside OpenCV, a library written in C. This service is written in Go. Whenever Go needs something from C, it has to go up to a counter and ask, and every trip costs the same however small the request.

The original glue made that trip for every value in the image. To prepare one 960×960 photo it went to the counter about 11 million times. Each time it asked for all three colours of a pixel, kept one and threw the other two away. It wrote each answer on a fresh scrap of paper: 2.76 million of them, which then had to be swept up. It was like copying a book by asking the librarian for one letter at a time.

### Borrow the book

The fix is to stop asking for letters and borrow the whole book. Go now looks directly at OpenCV's block of pixels, without copying it, and works through it in a single pass.

That pass also puts the colours in the order the model wants. An image stores them dealt out in rotation, like cards: blue, green, red, blue, green, red. The model wants three neat piles: all the reds, then all the greens, then all the blues. So the loop deals the cards into piles, filling each pile from start to finish, on one sheet of memory set aside once and sized exactly to fit the answer. The model then reads that sheet as it is, with nothing copied on the way in.

Programmers call this *data-oriented design*. Instead of treating the image as a crowd of separate objects to question one by one, treat it as what it physically is, a long row of numbers, and shape the work around that row.

### What changed

| Tensor packing: BGR HWC `uint8` → normalized NCHW `float32` | Before: `GetVecbAt` per pixel, via cgo | After: one `DataPtrUint8` read |
|---|---|---|
| Detection input, 960×960 | 393 ms, 2,764,801 allocations | 2.35 ms, 1 allocation (167× faster) |
| Recognition input, one 320×48 line | 6.57 ms, 46,081 allocations | 0.05 ms, 1 allocation (126× faster) |

Packing the models' inputs and decoding their outputs now takes about 5 milliseconds per photo, plus a small fraction of a millisecond per line:

| Glue stage | Function | Cost |
|---|---|---|
| Detection tensor packing | `matToDetInput` | 2.35 ms per photo |
| DB post-processing: probability map → text boxes | `dbBoxesFromBitmap` | 2.1 ms per photo |
| Recognition tensor packing | `matToRecInput` | 0.05 ms per line |
| CTC greedy decode: character scores → text | `ctcGreedyDecode` | 0.02 ms per line |

*Measured on an Apple Silicon laptop.*

Almost all the remaining time belongs to the models, which is where it should go.

### Two habits that kept it honest

**The same answer, to the last digit.** Faster glue is worthless if it changes what the models read. The new loop does its arithmetic in exactly the same order as the old one, so its results are identical bit for bit. The old, slow version is kept on purpose, and the tests check one against the other (`internal/ocr/tensor_test.go`).

**Measure before believing.** One idea seemed obviously right: hand the recognizer all the lines at once instead of one by one. On 34 real photos it was 3% slower, and it changed the text on 22 of them, because short lines had to be padded with blank space to match long ones. The idea was dropped. Every change here started with a measurement, not a hunch (`internal/ocr/bench_test.go`).

## Development

[docs/DEVELOPMENT.md](docs/DEVELOPMENT.md) covers running the server in Docker, the test and benchmark container, profiling, and the loop every performance change goes through. Measurements and rejected ideas are recorded in [docs/performance.md](docs/performance.md).

## Repository layout

| Path | What is there |
|---|---|
| `cmd/server` | Entry point and command-line flags |
| `internal/ocr` | Engine pool, detection, recognition, the hot loops (`tensor.go`), benchmarks |
| `internal/handler` | HTTP routes and the result cache |
| `internal/account` | Sign-in, API keys and the request log (SQLite) |
| `internal/convert` | PDF and PPTX to page images (poppler, LibreOffice) |
| `internal/extract` | SIM serial, PUK and IMEI parsing |
| `web/` | Dashboard (React and Vite) |
| `scripts/` | Model download and packaging, the k6 load test |
| `bundled/` | Models and ONNX Runtime, packed for the Docker image |
