package ocr

import (
	"context"
	"fmt"
	"log"
	"runtime"
	"sync"
	"time"
)

// MaxDocPoolSize is the upper bound for the document-only OCR pool.
func MaxDocPoolSize() int {
	n := runtime.GOMAXPROCS(0)
	if n < 1 {
		n = 1
	}
	if n > 16 {
		n = 16
	}
	return n
}

// DefaultPoolSize sizes the SIM/general OCR pool (unchanged semantics: cap 8).
func DefaultPoolSize(intraThreads int) int {
	if intraThreads <= 0 {
		intraThreads = 1
	}
	n := runtime.GOMAXPROCS(0) / intraThreads
	if n < 1 {
		n = 1
	}
	if n > 8 {
		n = 8
	}
	return n
}

// DefaultDocPoolSize sizes the document OCR pool for multi-page PDFs/PPTX.
func DefaultDocPoolSize(intraThreads int) int {
	if intraThreads <= 0 {
		intraThreads = 1
	}
	n := runtime.GOMAXPROCS(0) / intraThreads
	if n < 2 {
		n = 2
	}
	max := MaxDocPoolSize()
	if n > max {
		n = max
	}
	return n
}

// Pool holds N isolated ONNX engine slots (det+rec session pairs) and is the
// single concurrency budget for the pipeline.
type Pool struct {
	slots chan *Engine
	size  int
}

// closeTimeout bounds how long Close waits for in-flight engines to return.
// An ONNX Run cannot be cancelled, so without this a single wedged inference
// would block shutdown forever.
const closeTimeout = 10 * time.Second

// Pool implements engineLease.
var _ engineLease = (*Pool)(nil)

func NewPool(cfg EngineConfig, size int) (*Pool, error) {
	if size < 1 {
		size = 1
	}

	log.Printf("[ocr] warming engine pool (%d slots in parallel)...", size)

	engines := make([]*Engine, size)
	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
	)
	for i := 0; i < size; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			log.Printf("[ocr] warming pool slot %d/%d...", slot+1, size)
			eng, err := newEngine(cfg)
			if err != nil {
				errOnce.Do(func() {
					firstErr = fmt.Errorf("pool slot %d/%d: %w", slot+1, size, err)
				})
				return
			}
			engines[slot] = eng
			log.Printf("[ocr] pool slot %d/%d ready", slot+1, size)
		}(i)
	}
	wg.Wait()

	if firstErr != nil {
		discardEngines(engines)
		return nil, firstErr
	}

	p := &Pool{
		slots: make(chan *Engine, size),
		size:  size,
	}
	for _, eng := range engines {
		p.slots <- eng
	}
	log.Printf("[ocr] engine pool ready slots=%d intra_threads=%d inter_threads=%d",
		size, cfg.IntraThreads, cfg.InterThreads)
	return p, nil
}

func discardEngines(engines []*Engine) {
	for _, eng := range engines {
		if eng == nil {
			continue
		}
		eng.closeSessions()
		releaseORTEnvironment()
	}
}

// Size returns the number of engine slots.
func (p *Pool) Size() int {
	if p == nil {
		return 0
	}
	return p.size
}

// Process decodes imgBytes and runs the full OCR pipeline. It is the single
// entry point: admission is implicit because every inference borrows from the
// engine budget, so there is no separate permit to acquire or skip.
func (p *Pool) Process(ctx context.Context, imgBytes []byte, requestType string) OCRResult {
	return processImage(ctx, p, imgBytes, requestType)
}

func (p *Pool) ProcessLines(ctx context.Context, imgBytes []byte) LinesResult {
	return processLines(ctx, p, imgBytes)
}

func (p *Pool) acquireEngine(ctx context.Context) (*Engine, error) {
	select {
	case eng := <-p.slots:
		return eng, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("OCR pool wait: %w", ctx.Err())
	}
}

func (p *Pool) releaseEngine(eng *Engine) {
	p.slots <- eng
}

// Close drains and destroys all pool slots, giving up after closeTimeout if
// engines are still pinned by uninterruptible in-flight inference.
func (p *Pool) Close() error {
	if p == nil || p.slots == nil {
		return nil
	}
	deadline := time.After(closeTimeout)
	for i := 0; i < p.size; i++ {
		select {
		case eng := <-p.slots:
			eng.closeSessions()
			releaseORTEnvironment()
		case <-deadline:
			leaked := p.size - i
			log.Printf("[ocr] pool close timed out after %s; %d engine(s) still in flight, leaking their sessions", closeTimeout, leaked)
			return fmt.Errorf("pool close timeout: %d engine(s) still in flight", leaked)
		}
	}
	p.slots = nil
	return nil
}
