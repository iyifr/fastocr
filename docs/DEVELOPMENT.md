# Developing fastocr

Everything here runs in Docker. You don't need Go, OpenCV or ONNX Runtime on your machine, only Docker and about 8 GB of free disk: each image is about 3 GB.

All commands run from the repository root.

## The two images

| | `Dockerfile` | `Dockerfile.bench` |
|---|---|---|
| Used for | running the server | tests, benchmarks and profiles |
| Your code | compiled into the image, so rebuild after every change | your checkout is mounted at `/src`, so there's nothing to rebuild |
| ONNX Runtime | comes from `bundled/ocr-models.tar.gz`, linux x86-64 only | downloaded for the image's own architecture |
| On Apple Silicon | runs as x86-64 under emulation | runs natively on arm64 |
| Extras | poppler and LibreOffice for PDF and PPTX | the Go toolchain |

Emulation is slow. `testdata/image1.jpeg` takes 765 ms in the emulated server and 467 ms in the native bench container on the same laptop. Use the server to check behavior and the bench container to measure speed.

## Run the server

```sh
echo "AUTH_SECRET=$(openssl rand -hex 32)" >> .env    # once; .env is git-ignored
docker compose up --build
```

The first build takes a few minutes: the system packages are slow to install, and so is the cgo build. The server is ready when the log says `listening on [::]:8000, accepting requests`. On first start it unpacks the models into a volume, so later starts are quicker.

| Port | What |
|---|---|
| 8180 | the API, with interactive docs at `/docs` |
| 6060 | Go's pprof endpoints (`/debug/pprof/`) |

The code is compiled into the image, so after you change Go code run `docker compose up --build -d` again. Some other commands you'll use:

```sh
docker compose logs -f ssp-scan-go     # follow the log
docker compose down                    # stop; accounts and keys are kept
docker compose down -v                 # stop and delete accounts, keys and the model cache
```

To get an API key, follow the sign-in steps in the [README quick start](../README.md#quick-start).

### What compose sets

`docker-compose.yml` is set up for local use only.

| Setting | Value | Why |
|---|---|---|
| `AUTH_SECRET` | read from `.env` | signs sessions. The server won't start without it, and it must be at least 32 characters |
| `AUTH_DEV_MAILER` | `1` | prints sign-in codes to the log instead of sending email |
| `COOKIE_INSECURE` | `1` | lets the session cookie work over `http://localhost` |
| `FASTOCR_DB` | `/data/fastocr.db` | SQLite for accounts and keys, stored in the `ocr-data` volume |
| `--threads 1` | | ONNX Runtime threads per session, the same as production |
| `--ocr-pool-size 5` | | engines for SIM, MiFi and general OCR |
| `--doc-pool-size 0` | | document engines; 0 means automatic, capped at 16 |
| `--concurrency 32` | | the largest number of connections served at once |
| `--pprof :6060` | | turns on pprof; an empty value turns it off |

The other flags (`--model-set`, `--inter-threads`, and the buffer sizes) are documented in `cmd/server/main.go`.

## The bench container

Build it once. It takes about half a minute after the base image has been pulled:

```sh
docker build -f Dockerfile.bench -t ssp-scan-bench .
```

Unpack the models into `./models`. The folder is git-ignored:

```sh
mkdir -p models && tar -xzf bundled/ocr-models.tar.gz -C models
```

The bundle also contains an x86-64 `libonnxruntime.so`. The bench image ignores it, because it sets `ORT_LIB_PATH` to its own native copy.

Define a helper in your shell. It works in bash and zsh:

```sh
fb() { docker run --rm -v "$PWD":/src -w /src -v fastocr-gocache:/root/.cache/go-build ssp-scan-bench "$@"; }
```

`fb <command>` runs a command inside the container against your current checkout. The `fastocr-gocache` volume keeps Go's build cache between runs, so the first run spends about 12 s compiling OpenCV bindings and later runs start in under a second. To set an environment variable, use `env`, as in `fb env NAME=value go test ...`.

## Tests

```sh
fb go test ./...                                      # every package, about 25 s cold
fb go test -run 'BitIdenticalToSlow' -v ./internal/ocr/
```

The second line runs the exactness tests. They feed the same odd-sized image through the fast tensor packing and the old per-pixel version, and fail if a single float differs.

Tests that need the models skip unless you point them at the models:

```sh
fb env FASTOCR_TEST_MODELS=/src/models go test -count=1 ./internal/ocr/
```

The `TestE2E_*` tests in `e2e_test.go` call a running server (`RUN_E2E=1`, `E2E_SERVER_ADDR`), but they send no API key. Against the current server they fail with `401 missing_api_key`.

## Benchmarks

### Stage benchmarks

These time the work that happens around the two models, on one image (`testdata/sim_layout_a.jpeg`; set `BENCH_IMAGE` to use another one):

```sh
fb go test -run '^$' -bench 'MatTo|DBBoxes|CTC' -benchmem ./internal/ocr/
```

| Benchmark | What it times | linux/arm64 container |
|---|---|---|
| `MatToDetInput` | packing a 960×960 image into the detection tensor | 2.4–2.6 ms, 1 alloc |
| `MatToDetInputSlow` | the old per-pixel packing, kept for comparison | 394–429 ms, 2,764,802 allocs |
| `MatToRecInput` | packing one line of text into the recognition tensor | 65–71 µs, 1 alloc |
| `MatToRecInputSlow` | the old per-pixel version | 6.6 ms, 46,081 allocs |
| `DBBoxesFromBitmap` | turning the detection map into text boxes | 2.2–2.4 ms, 49 allocs |
| `CTCGreedyDecode` | turning recognition output into characters | 24–26 µs, 4 allocs |

`Decode`, `BuildPreprocessContext` and `FallbackVariants` are also in `internal/ocr/bench_test.go`.

### Model benchmarks

These run ONNX Runtime itself. The engine logs every model it loads to stderr, and `go test` mixes stderr into its output. To get clean output, compile the test binary and throw stderr away:

```sh
fb sh -c 'go test -c -o /tmp/ocr.test ./internal/ocr && cd internal/ocr &&
  /tmp/ocr.test -test.run "^$" -test.bench "Inference" -test.benchmem -test.count 3 2>/dev/null'
```

| Benchmark | linux/arm64 container |
|---|---|
| `InferenceDetect` | 172–176 ms, 48 allocs |
| `InferenceRecognize` (one line) | 28.5–29.5 ms, 19 allocs |
| `InferenceDetectAndRecognize` | about 368 ms |

The `cd internal/ocr` matters because the default `BENCH_IMAGE` is a relative path. Running `docker run --rm -v "$PWD":/src -w /src ssp-scan-bench` with no command runs every benchmark, with the logs mixed in.

### Comparing two runs

One run proves little. Save at least six samples on each side and compare them with benchstat. Put the results in `bench/`, which is git-ignored:

```sh
mkdir -p bench
fb go test -run '^$' -bench 'MatToRecInput$' -benchmem -count 6 ./internal/ocr/ > bench/before.txt
# ...make your change...
fb go test -run '^$' -bench 'MatToRecInput$' -benchmem -count 6 ./internal/ocr/ > bench/after.txt
fb go run golang.org/x/perf/cmd/benchstat@latest bench/before.txt bench/after.txt
```

A `~` in the result means the difference is within the noise. The noise is real: in one run of six, one sample took 109 µs while the other five took 66–72 µs, which put ±56% on the mean. Close heavy programs, run again, and only trust a change that benchstat reports as a percentage instead of `~`.

## The end-to-end profile

`TestProfileGeneralOCR` runs the whole general OCR path on every image in a folder and prints where the time went:

```sh
fb env FASTOCR_TEST_MODELS=/src/models FASTOCR_PROFILE_DIR=/src/testdata FASTOCR_PROFILE_RUNS=3 \
  go test ./internal/ocr -run TestProfileGeneralOCR -v -count=1 2>&1 | grep -v '\[ocr\]'
```

Example output from a single run (`FASTOCR_PROFILE_RUNS=1`) on an Apple Silicon laptop, trimmed:

```
image                  KB boxes |  decode     det  detinf    crop     rec |   total     p90 ms/box | text
image1.jpeg            17     8 |     0.3    26.4    25.0     0.3   440.0 |   467.1   467.1   55.0 | 3f2e6cf8
mifi_imei.png         103     7 |     4.8   129.9   126.0     0.3   229.2 |   364.2   364.2   32.7 | 57f687be
sim_layout_a.jpeg     394     6 |    25.5   169.9   165.0     1.9   191.0 |   388.4   388.4   31.8 | 65eac414
sim_layout_b.jpeg     442     5 |    21.6   124.2   121.0     1.0   190.5 |   337.3   337.3   38.1 | a7dfa975
ALL: n=4 p50=388.4ms p90=467.1ms max=467.1ms
```

- `det` is all of detection; `detinf` is the ONNX run inside it. The gap between them is the glue code.
- `text` is the first 8 hex characters of a SHA-256 of the recognized text. If it stays the same after your change, the output did not change. The test also fails if the text differs between runs of the same image.
- `FASTOCR_PROFILE_RUNS` sets runs per image (default 5, after one warm-up). `FASTOCR_PROFILE_INTRA` sets ONNX threads (default 1, the same as production).

The four images in `testdata/` are a smoke test. For real decisions, use a larger set of your own images. Put them inside the repo so the container can see them, for example in `bench/images/`, and set `FASTOCR_PROFILE_DIR=/src/bench/images`. [performance.md](performance.md) used 34 images.

## Profiling

### A single stage

```sh
fb go test -run '^$' -bench 'MatToDetInputSlow$' -cpuprofile /src/slow.prof ./internal/ocr/
fb go tool pprof -top -nodecount 10 /src/slow.prof
rm slow.prof ocr.test    # go test leaves the test binary behind
```

For the old per-pixel packing, `gocv.(*Mat).GetVecbAt` accounts for over 90% of the time and `runtime.cgocall` for about two-thirds. That is the cost of crossing from Go into C once per pixel channel. This profile is how the bottleneck was found.

### The running server

Send requests to the server and record a CPU profile while they run. General OCR results are cached per user and image, so profile with the SIM route or with several different images:

```sh
for i in $(seq 1 12); do
  curl -s -o /dev/null -H "Authorization: Bearer $FASTOCR_KEY" \
    -F file=@testdata/sim_layout_b.jpeg -F type=SIM http://localhost:8180/ocr/upload
done &
curl -s -o server.prof 'http://localhost:6060/debug/pprof/profile?seconds=8'; wait
fb go tool pprof -top -nodecount 12 /src/server.prof
```

In one 8-second profile of SIM requests, 95% of server CPU was in `runtime.cgocall` under ONNX Runtime's `Run`: 58% in recognition and 37% in detection. The tensor packing was under 1%. Under emulation the absolute times are inflated, so use this to see where the time goes, not how much of it there is.

## Making a change faster

This is the loop the existing speedups went through.

1. **Find the cost.** Start with the end-to-end profile and a CPU profile. Change the code that the profile shows is slow, not the code you suspect.
2. **Give it a benchmark.** If the slow part has no benchmark of its own in `bench_test.go`, add one, so that you can time that part alone.
3. **Record a baseline.** Run `-count 6` into `bench/before.txt`.
4. **Keep the old version.** Rename the current code `...Slow`, keep it in the package, and add a test asserting that the new code gives exactly the same output. Look at `tensor_test.go` for the pattern, including the odd image sizes that catch stride bugs.
5. **Make the change.** Run the tests, run `bench/after.txt`, and run benchstat.
6. **Check the whole path.** Run the profile test again. The `text` hashes must not change, and `total` should move by about what the stage benchmark predicts. Then rebuild the server and check `Server-Timing` with curl.
7. **Write it down.** Add the numbers to [performance.md](performance.md), including ideas that didn't work. Batched recognition is there because it was 3% slower and changed the text on 22 of 34 images.

If a change could alter the text for an image, bump `resultCacheVersion` in `internal/handler/cache.go`. Otherwise users get cached results from the old code for up to 24 hours.

## The dashboard

```sh
cd web
pnpm install
pnpm dev
```

Vite serves the dashboard and proxies `/api/*` to the server on http://localhost:8180, so the session cookie stays first-party. Set `API_PROXY_TARGET` to proxy to a different server. The base URL shown in the docs page's code samples comes from `VITE_API_URL`, which defaults to https://fastocr.fly.dev.

## Troubleshooting

| You see | Cause and fix |
|---|---|
| `required variable AUTH_SECRET is missing a value: set AUTH_SECRET (32+ chars) in .env` | create `.env` as shown in [Run the server](#run-the-server) |
| `migrate sqlite: unable to open database file (14)` | the database folder doesn't exist. The server doesn't create it, so mount a volume or create the folder at `FASTOCR_DB`'s path |
| `libonnxruntime.so does not match host architecture arm64` from `scripts/extract_models.sh` | expected on Apple Silicon. The files are still unpacked, and the bench image uses its own runtime. Plain `tar` (above) avoids the message |
| `go.mod requires go >= 1.26.0 (running go 1.25.5; GOTOOLCHAIN=local)` | your `ssp-scan-bench` image is older than the Go pin in `Dockerfile.bench`. Rebuild it |
| `[ocr] ...` lines mixed into benchmark output | compile the test binary and drop stderr, as in [Model benchmarks](#model-benchmarks) |
| `models dir unavailable` or `engine init failed` when benchmarking | `./models` is empty. Unpack the bundle as shown in [The bench container](#the-bench-container) |
| `set FASTOCR_TEST_MODELS to a models directory` | that test needs the models. Pass `env FASTOCR_TEST_MODELS=/src/models` |
| `401 missing_api_key` from `scripts/load_test.js` or `TestE2E_*` | neither sends an API key yet |
