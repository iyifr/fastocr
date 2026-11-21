package ocr

import (
	"log"
	"sync"

	ort "github.com/yalue/onnxruntime_go"
)

var (
	ortEnvMu     sync.Mutex
	ortEnvRefs   int
	ortEnvInited bool
)

func acquireORTEnvironment(modelsDir string) error {
	ortEnvMu.Lock()
	defer ortEnvMu.Unlock()

	if ortEnvInited {
		ortEnvRefs++
		return nil
	}

	libPath := findORTLib(modelsDir)
	if libPath != "" {
		ort.SetSharedLibraryPath(libPath)
	}
	if err := ort.InitializeEnvironment(); err != nil {
		return err
	}
	log.Printf("[ocr] ONNX Runtime initialized (lib=%s)", libPath)
	ortEnvInited = true
	ortEnvRefs = 1
	return nil
}

func releaseORTEnvironment() error {
	ortEnvMu.Lock()
	defer ortEnvMu.Unlock()

	if ortEnvRefs <= 0 {
		return nil
	}
	ortEnvRefs--
	if ortEnvRefs > 0 {
		return nil
	}
	ortEnvInited = false
	return ort.DestroyEnvironment()
}
