package main

import (
	"flag"
	"log"
	"net"
	"net/http"
	_ "net/http/pprof"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	_ "go.uber.org/automaxprocs"

	"github.com/iyifr/fastocr/internal/handler"
	"github.com/iyifr/fastocr/internal/ocr"
	"github.com/valyala/fasthttp"
)

func main() {
	addr := flag.String("addr", ":8180", "listen address")
	modelsDir := flag.String("models", "./models", "path to ONNX model directory")
	modelSet := flag.String("model-set", ocr.ModelSetAuto, "OCR model set: auto, hybrid, ppocrv5, ppocrv4")
	detModel := flag.String("det-model", "", "override detection ONNX path")
	recModel := flag.String("rec-model", "", "override recognition ONNX path")
	dictPath := flag.String("dict", "", "override recognition dictionary path")
	intraThreads := flag.Int("threads", 4, "ONNX intra-op threads per session")
	interThreads := flag.Int("inter-threads", 1, "ONNX inter-op threads")
	concurrency := flag.Int("concurrency", 200, "fasthttp max concurrent connections")
	readBufferSize := flag.Int("read-buffer-size", 16*1024, "fasthttp per-connection read buffer (bytes)")
	writeBufferSize := flag.Int("write-buffer-size", 16*1024, "fasthttp per-connection write buffer (bytes)")
	ocrPoolSize := flag.Int("ocr-pool-size", 1, "SIM/general engine slots (0=auto: GOMAXPROCS/threads, cap 8)")
	docPoolSize := flag.Int("doc-pool-size", 0, "document OCR engine slots for PDF/PPTX (0=auto: GOMAXPROCS/threads, cap 16)")
	pprofAddr := flag.String("pprof", ":6060", "net/http pprof listen address (empty to disable)")

	ocrMaxInflight := flag.Int("ocr-max-inflight", 0, "DEPRECATED: folded into -ocr-pool-size (used only as the budget when -ocr-pool-size=0)")
	flag.Int("strategy-workers", 0, "DEPRECATED: ignored; fan-out is now throttled by the engine budget")

	flag.Parse()

	simBudget := *ocrPoolSize
	if simBudget <= 0 {
		if *ocrMaxInflight > 0 {
			simBudget = *ocrMaxInflight
		} else {
			simBudget = ocr.DefaultPoolSize(*intraThreads)
		}
	}
	docBudget := *docPoolSize
	if docBudget <= 0 {
		docBudget = ocr.DefaultDocPoolSize(*intraThreads)
	}

	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds | log.Lshortfile)
	warnDeprecatedFlags()
	log.Printf("[startup] ssp-scan-go initializing addr=%s models=%s model_set=%s (GOMAXPROCS=%d, onnx_intra=%d, onnx_inter=%d, sim_pool=%d, doc_pool=%d, fasthttp_concurrency=%d, request_timeout=%s, document_timeout=%s, max_body=%d)",
		*addr, *modelsDir, *modelSet, runtime.GOMAXPROCS(0), *intraThreads, *interThreads, simBudget, docBudget, *concurrency, handler.RequestTimeout, handler.DocumentTimeout, handler.MaxRequestBodySize)

	if *pprofAddr != "" {
		go func() {
			log.Printf("[startup] pprof listening on %s", *pprofAddr)
			if err := http.ListenAndServe(*pprofAddr, nil); err != nil {
				log.Printf("[startup] pprof server error: %v", err)
			}
		}()
	}

	cfg := ocr.EngineConfig{
		ModelsDir:    *modelsDir,
		ModelSet:     *modelSet,
		DetModel:     *detModel,
		RecModel:     *recModel,
		DictPath:     *dictPath,
		IntraThreads: *intraThreads,
		InterThreads: *interThreads,
	}

	simPool, err := ocr.NewPool(cfg, simBudget)
	if err != nil {
		log.Fatalf("[startup] failed to initialize SIM OCR pool: %v", err)
	}
	defer simPool.Close()
	log.Printf("[startup] SIM OCR pool ready (%d slots)", simBudget)

	docCfg := cfg
	docCfg.DocMode = true
	docPool, err := ocr.NewPool(docCfg, docBudget)
	if err != nil {
		log.Fatalf("[startup] failed to initialize document OCR pool: %v", err)
	}
	defer docPool.Close()
	log.Printf("[startup] document OCR pool ready (%d slots)", docBudget)

	h := handler.New(simPool, docPool)

	server := &fasthttp.Server{
		Handler:                       h.Route,
		Name:                          "ssp-scan-go",
		Concurrency:                   *concurrency,
		MaxRequestBodySize:            handler.MaxRequestBodySize,
		ReadTimeout:                   0,
		WriteTimeout:                  0,
		ReadBufferSize:                *readBufferSize,
		WriteBufferSize:               *writeBufferSize,
		DisableHeaderNamesNormalizing: true,
		NoDefaultServerHeader:         true,
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatalf("[startup] listen %s: %v", *addr, err)
	}

	done := make(chan os.Signal, 1)
	signal.Notify(done, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-done
		log.Println("[shutdown] shutting down...")
		_ = server.Shutdown()
	}()

	log.Printf("[startup] ssp-scan-go ready — listening on %s, accepting requests", ln.Addr())
	log.Printf("[startup]   health: GET  /")
	log.Printf("[startup]   ocr:      POST /ocr  POST /ocr/upload")
	log.Printf("[startup]   general:  POST /ocr/general  POST /ocr/general/upload")
	log.Printf("[startup]   document: POST /document/ocr")
	log.Printf("[startup]   docs:     GET  /docs")
	if err := server.Serve(ln); err != nil {
		log.Fatalf("[startup] server error: %v", err)
	}
}

func warnDeprecatedFlags() {
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "strategy-workers":
			log.Printf("[startup] WARNING: -strategy-workers is deprecated and ignored; fan-out concurrency is now bounded by the engine budget (-ocr-pool-size)")
		case "ocr-max-inflight":
			log.Printf("[startup] WARNING: -ocr-max-inflight is deprecated; the engine pool size is the single OCR budget (this flag is used only when -ocr-pool-size=0)")
		}
	})
}
