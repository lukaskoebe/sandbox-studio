package memory

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/hybridgroup/yzma/pkg/llama"
)

// llamaModel is embeddinggemma-300m loaded in this process through llama.cpp, by yzma
// (purego, no cgo). Studio never loads it in its own process: a native fault in llama.cpp
// ends the process it runs in, so the embedding child (RunEmbedChild) loads it, and Llama
// talks to that child.
type llamaModel struct {
	mu    sync.Mutex // llama.cpp contexts are not safe for concurrent use
	model llama.Model
	lctx  llama.Context
	vocab llama.Vocab
	dims  int32
	most  int // the tokens of the longest text the context embedded
}

const (
	// nCtx is embeddinggemma's context length; longer input is truncated.
	nCtx = 2048
	// maxQueryTokens truncates a query. What it is compared with are chunks of at most
	// maxChunkRunes, and a whole context of tokens takes over 10 s on a small CPU, longer than
	// an agent waits for what it recalls.
	maxQueryTokens = 512
	// keepTokens is the longest text whose context is kept (trim).
	keepTokens = 256
)

// llamaLibs loads llama.cpp's libraries once a process: a library that doesn't load won't
// load later in it either.
var llamaLibs struct {
	once sync.Once
	err  error
}

// loadLlama loads llama.cpp from libDir and the model at modelPath. It fails with an
// Unavailable when the libraries don't load, and llama.cpp's errors go to logTo.
func loadLlama(libDir, modelPath string, logTo io.Writer) (*llamaModel, error) {
	llamaLibs.once.Do(func() { llamaLibs.err = loadLlamaLibs(libDir, logTo) })
	if llamaLibs.err != nil {
		return nil, llamaLibs.err
	}
	m, err := llama.ModelLoadFromFile(modelPath, llama.ModelDefaultParams())
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", modelPath, err)
	}
	if m == 0 {
		return nil, errors.New("load embedding model: no model")
	}
	c, err := newContext(m)
	if err != nil {
		_ = llama.ModelFree(m) // it fails only on a zero handle
		return nil, err
	}
	return &llamaModel{model: m, lctx: c, vocab: llama.ModelGetVocab(m), dims: llama.ModelNEmbd(m)}, nil
}

func newContext(m llama.Model) (llama.Context, error) {
	params := llama.ContextDefaultParams()
	params.NCtx, params.NBatch, params.NUbatch = nCtx, nCtx, nCtx
	params.Embeddings = 1
	params.PoolingType = llama.PoolingTypeMean
	return llama.InitFromModel(m, params)
}

// trim gives back the memory a long text took. For each token of a text, llama.cpp reserves
// and zeroes a score for each of the vocabulary's 262,144 entries (1 MB a token), which
// embedding never reads, and a context keeps the most it ever reserved: one text of 2048
// tokens left 2.2 GB in use for good. A new context takes about 0.2 s; the model stays loaded.
func (l *llamaModel) trim() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.most <= keepTokens {
		return nil
	}
	_ = llama.Free(l.lctx) // it fails only on a zero handle
	l.lctx, l.most = 0, 0
	c, err := newContext(l.model)
	if err != nil {
		return err
	}
	l.lctx = c
	return nil
}

func loadLlamaLibs(libDir string, logTo io.Writer) error {
	unavailable := func(err error) error { return Unavailable{Err: err, Fix: loadHint(err)} }
	if err := llama.Load(libDir); err != nil {
		return unavailable(fmt.Errorf("load llama.cpp from %s: %w", libDir, err))
	}
	llama.LogSet(llamaErrorLog(logTo))
	if err := llama.Init(); err != nil {
		return unavailable(err)
	}
	// ggml loads its CPU backend from a library of its own and ignores one that fails to
	// open, which would only show as a model that fails to load.
	if llama.GGMLBackendRegCount() == 0 {
		return unavailable(fmt.Errorf("llama.cpp found no compute backend in %s: %w", libDir, errors.Join(llama.GGMLBackendLoadErrors(libDir)...)))
	}
	return nil
}

// llamaErrorLog is a llama.cpp log callback that writes its errors, and the lines that
// continue them, to w, and drops the rest (loading a model logs hundreds of lines). Created
// once: purego's callbacks are never freed.
func llamaErrorLog(w io.Writer) uintptr {
	errorLog.once.Do(func() {
		errorLog.cb = purego.NewCallback(func(level int32, text *byte, _ unsafe.Pointer) uintptr {
			errorLog.mu.Lock()
			defer errorLog.mu.Unlock()
			l := llama.LogLevel(level)
			if l != llama.LogLevelContinue {
				errorLog.on = l >= llama.LogLevelError
			}
			if errorLog.on && errorLog.w != nil {
				_, _ = io.WriteString(errorLog.w, cString(text))
			}
			return 0
		})
	})
	errorLog.mu.Lock()
	errorLog.w = w
	errorLog.mu.Unlock()
	return errorLog.cb
}

var errorLog struct {
	once sync.Once
	mu   sync.Mutex // ggml's threads may log at once
	cb   uintptr
	w    io.Writer
	on   bool // the last line that wasn't a continuation was an error
}

// cString is the NUL-terminated string at p, which C owns.
func cString(p *byte) string {
	if p == nil {
		return ""
	}
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return string(unsafe.Slice(p, n))
}

// Unavailable is a Prepare error that lasts until Studio restarts: llama.cpp's libraries
// don't load on this host, or its process kept crashing. Fix, when known, says what to do.
type Unavailable struct {
	Err error
	Fix string
}

func (u Unavailable) Error() string {
	if u.Fix == "" {
		return u.Err.Error()
	}
	return u.Err.Error() + ". " + u.Fix
}

func (u Unavailable) Unwrap() error { return u.Err }

// loadHint says how to fix a library that can't find its dependencies: the prebuilt Linux
// llama.cpp is an Ubuntu build, which needs libstdc++ and libgomp where glibc looks.
func loadHint(err error) string {
	if !strings.Contains(err.Error(), "cannot open shared object file") {
		return ""
	}
	alt := " Or set STUDIO_LLAMA_LIB to the lib directory of a llama.cpp " + LlamaTag + " built for this system. Then restart Studio."
	if _, statErr := os.Stat("/etc/NIXOS"); statErr == nil {
		return "The prebuilt llama.cpp is an Ubuntu build: on NixOS, enable programs.nix-ld with programs.nix-ld.libraries = [ pkgs.stdenv.cc.cc.lib pkgs.llvmPackages.openmp ] (libstdc++ and libgomp)." + alt
	}
	return "The prebuilt llama.cpp needs libstdc++ and libgomp: install them (Debian and Ubuntu: libstdc++6 libgomp1)." + alt
}

// close frees the model.
func (l *llamaModel) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	// They fail only on zero handles, which a loaded model doesn't have.
	_ = llama.Free(l.lctx)
	_ = llama.ModelFree(l.model)
}

// documentPrompt is embeddinggemma's document prompt.
func documentPrompt(title, text string) string {
	if title == "" {
		title = "none"
	}
	return "title: " + title + " | text: " + text
}

// queryPrompt is embeddinggemma's retrieval-query prompt.
func queryPrompt(text string) string { return "task: search result | query: " + text }

// embed returns the unit vector of the first limit tokens of text, a prompt.
func (l *llamaModel) embed(text string, limit int) ([]float32, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	mem, err := llama.GetMemory(l.lctx)
	if err != nil {
		return nil, err
	}
	// embeddinggemma attends both ways, so llama.cpp gives its context no KV memory and
	// decodes each batch on its own; a model with memory keeps the last text's tokens.
	if mem != 0 {
		if err := llama.MemoryClear(mem, true); err != nil {
			return nil, err
		}
	}
	tokens := llama.Tokenize(l.vocab, text, true, true)
	if len(tokens) > limit {
		tokens = tokens[:limit]
	}
	if len(tokens) == 0 {
		return nil, errors.New("the text has no tokens")
	}
	l.most = max(l.most, len(tokens))
	_, err = llama.Decode(l.lctx, llama.BatchGetOne(tokens))
	// The batch points at tokens, a pointer C wrote into Go memory where the garbage
	// collector doesn't see it: tokens must live until llama.cpp read them.
	runtime.KeepAlive(tokens)
	if err != nil {
		return nil, err
	}
	v, err := llama.GetEmbeddingsSeq(l.lctx, 0, l.dims)
	if err != nil {
		return nil, err
	}
	if len(v) == 0 {
		return nil, errors.New("llama.cpp returned no embedding")
	}
	// v is llama.cpp's buffer, which the next text overwrites.
	return normalize(append([]float32(nil), v...)), nil
}
