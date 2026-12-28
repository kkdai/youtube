// Package ejs runs the embedded yt-dlp/ejs solver inside goja to solve YouTube
// player n-parameter and signature challenges without external JS runtimes.
package ejs

import (
	"container/list"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/dop251/goja"
)

//go:embed yt.solver.lib.min.js
var solverLibJS string

//go:embed yt.solver.core.min.js
var solverCoreJS string

const (
	maxCachedPlayers  = 8
	maxScriptDuration = 3 * time.Minute
)

var (
	solverProgOnce sync.Once
	solverProg     *goja.Program
	solverProgErr  error

	invokeProgOnce sync.Once
	invokeProg     *goja.Program
	invokeProgErr  error
)

func getSolverPrograms() (*goja.Program, *goja.Program, error) {
	solverProgOnce.Do(func() {
		src := solverLibJS + "\n" +
			"function require(n){return (lib.lib||lib)[n];}\n" +
			"if(typeof structuredClone!=='function'){globalThis.structuredClone=function(x){return JSON.parse(JSON.stringify(x));};}\n" +
			solverCoreJS
		solverProg, solverProgErr = goja.Compile("ejs_bundle.js", src, false)
	})
	if solverProgErr != nil {
		return nil, nil, fmt.Errorf("ejs: compile solver bundle: %w", solverProgErr)
	}

	invokeProgOnce.Do(func() {
		invokeProg, invokeProgErr = goja.Compile("ejs_invoke.js", "JSON.stringify((jsc.default||jsc)(JSON.parse(__ejs_input)))", false)
	})
	if invokeProgErr != nil {
		return nil, nil, fmt.Errorf("ejs: compile solver invocation: %w", invokeProgErr)
	}

	return solverProg, invokeProg, nil
}

// Player holds a preprocessed YouTube player script ready for challenge solving.
type Player struct {
	preprocessed string
}

type cacheEntry struct {
	key    [sha256.Size]byte
	player *Player
}

type inflightCall struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	player  *Player
	err     error
}

type playerCache struct {
	mu       sync.Mutex
	maxSize  int
	lru      *list.List
	entries  map[[sha256.Size]byte]*list.Element
	inflight map[[sha256.Size]byte]*inflightCall
}

func newPlayerCache(maxSize int) *playerCache {
	return &playerCache{
		maxSize:  maxSize,
		lru:      list.New(),
		entries:  make(map[[sha256.Size]byte]*list.Element),
		inflight: make(map[[sha256.Size]byte]*inflightCall),
	}
}

var globalCache = newPlayerCache(maxCachedPlayers)

// Preprocess parses and preprocesses a raw YouTube player JS script.
// Results are cached process-wide by SHA-256 of playerJS. Concurrent callers
// for the same player share a single preprocessing run, while each caller's
// context cancellation returns promptly without failing other waiters.
func Preprocess(ctx context.Context, playerJS []byte) (*Player, error) {
	return globalCache.getOrPreprocess(ctx, playerJS, preprocessRaw)
}

func (c *playerCache) getOrPreprocess(
	ctx context.Context,
	playerJS []byte,
	work func(context.Context, []byte) (*Player, error),
) (*Player, error) {
	if len(playerJS) == 0 {
		return nil, errors.New("ejs: empty player script")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	key := sha256.Sum256(playerJS)

	c.mu.Lock()
	if elem, ok := c.entries[key]; ok {
		c.lru.MoveToFront(elem)
		player := elem.Value.(*cacheEntry).player
		c.mu.Unlock()
		return player, nil
	}

	call, ok := c.inflight[key]
	if !ok {
		workCtx, cancel := context.WithCancel(context.Background())
		call = &inflightCall{
			done:   make(chan struct{}),
			cancel: cancel,
		}
		c.inflight[key] = call

		// Copy playerJS so the caller mutating its slice cannot race with the worker.
		jsCopy := append([]byte(nil), playerJS...)
		go func() {
			defer cancel()
			player, err := work(workCtx, jsCopy)

			c.mu.Lock()
			if c.inflight[key] == call {
				delete(c.inflight, key)
			}
			if err == nil && player != nil {
				c.putLocked(key, player)
			}
			call.player = player
			call.err = err
			close(call.done)
			c.mu.Unlock()
		}()
	}
	call.waiters++
	c.mu.Unlock()

	select {
	case <-call.done:
		return call.player, call.err
	case <-ctx.Done():
		c.mu.Lock()
		call.waiters--
		if call.waiters == 0 {
			if c.inflight[key] == call {
				delete(c.inflight, key)
			}
			call.cancel()
		}
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *playerCache) putLocked(key [sha256.Size]byte, player *Player) {
	if elem, ok := c.entries[key]; ok {
		elem.Value.(*cacheEntry).player = player
		c.lru.MoveToFront(elem)
		return
	}
	elem := c.lru.PushFront(&cacheEntry{key: key, player: player})
	c.entries[key] = elem
	for c.lru.Len() > c.maxSize {
		oldest := c.lru.Back()
		if oldest == nil {
			break
		}
		c.lru.Remove(oldest)
		delete(c.entries, oldest.Value.(*cacheEntry).key)
	}
}

type solverRequest struct {
	Type       string   `json:"type"`
	Challenges []string `json:"challenges"`
}

type playerInput struct {
	Type               string          `json:"type"`
	Player             string          `json:"player"`
	OutputPreprocessed bool            `json:"output_preprocessed"`
	Requests           []solverRequest `json:"requests"`
}

type preprocessedInput struct {
	Type               string          `json:"type"`
	PreprocessedPlayer string          `json:"preprocessed_player"`
	Requests           []solverRequest `json:"requests"`
}

type solverResponse struct {
	Type  string             `json:"type"`
	Error string             `json:"error"`
	Data  map[string]*string `json:"data"`
}

type solverOutput struct {
	Type               string           `json:"type"`
	Error              string           `json:"error"`
	PreprocessedPlayer string           `json:"preprocessed_player"`
	Responses          []solverResponse `json:"responses"`
}

func preprocessRaw(ctx context.Context, playerJS []byte) (*Player, error) {
	input := playerInput{
		Type:               "player",
		Player:             string(playerJS),
		OutputPreprocessed: true,
		Requests:           []solverRequest{},
	}

	out, err := runSolver(ctx, input)
	if err != nil {
		return nil, fmt.Errorf("ejs: preprocess player: %w", err)
	}
	if out.PreprocessedPlayer == "" {
		return nil, errors.New("ejs: preprocess player: empty preprocessed output")
	}

	return &Player{preprocessed: out.PreprocessedPlayer}, nil
}

// Solve evaluates the requested n and/or sig challenges against the preprocessed
// player. An empty input is skipped and its corresponding output is empty.
func (p *Player) Solve(ctx context.Context, n, sig string) (nOut, sigOut string, err error) {
	if p == nil || p.preprocessed == "" {
		return "", "", errors.New("ejs: nil or uninitialized player")
	}
	if n == "" && sig == "" {
		return "", "", nil
	}

	var requests []solverRequest
	nIdx, sigIdx := -1, -1
	if n != "" {
		nIdx = len(requests)
		requests = append(requests, solverRequest{Type: "n", Challenges: []string{n}})
	}
	if sig != "" {
		sigIdx = len(requests)
		requests = append(requests, solverRequest{Type: "sig", Challenges: []string{sig}})
	}

	out, err := runSolver(ctx, preprocessedInput{
		Type:               "preprocessed",
		PreprocessedPlayer: p.preprocessed,
		Requests:           requests,
	})
	if err != nil {
		return "", "", fmt.Errorf("ejs: solve challenges: %w", err)
	}

	if len(out.Responses) != len(requests) {
		return "", "", fmt.Errorf("ejs: solve challenges: expected %d responses, got %d", len(requests), len(out.Responses))
	}

	if nIdx >= 0 {
		val, err := extractResult("n", n, out.Responses[nIdx])
		if err != nil {
			return "", "", err
		}
		if val == n {
			return "", "", errors.New("ejs: n challenge returned unchanged value")
		}
		nOut = val
	}

	if sigIdx >= 0 {
		val, err := extractResult("sig", sig, out.Responses[sigIdx])
		if err != nil {
			return "", "", err
		}
		sigOut = val
	}

	return nOut, sigOut, nil
}

func extractResult(kind, challenge string, resp solverResponse) (string, error) {
	if resp.Type == "error" {
		if resp.Error != "" {
			return "", fmt.Errorf("ejs: %s challenge failed: %s", kind, resp.Error)
		}
		return "", fmt.Errorf("ejs: %s challenge failed with error response", kind)
	}
	if resp.Type != "result" {
		return "", fmt.Errorf("ejs: %s challenge returned unexpected response type %q", kind, resp.Type)
	}
	valPtr, ok := resp.Data[challenge]
	if !ok || valPtr == nil || *valPtr == "" {
		return "", fmt.Errorf("ejs: %s challenge result missing or empty", kind)
	}
	return *valPtr, nil
}

func runSolver(ctx context.Context, input any) (*solverOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	bundleProg, invokeProg, err := getSolverPrograms()
	if err != nil {
		return nil, err
	}

	inputJSON, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("marshal input: %w", err)
	}

	raw, err := runInVM(ctx, bundleProg, invokeProg, string(inputJSON))
	if err != nil {
		return nil, err
	}

	var out solverOutput
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("unmarshal output: %w", err)
	}
	if out.Type == "error" {
		if out.Error != "" {
			return nil, fmt.Errorf("solver error: %s", out.Error)
		}
		return nil, errors.New("solver returned error response")
	}
	if out.Type != "result" {
		return nil, fmt.Errorf("unexpected solver output type %q", out.Type)
	}

	return &out, nil
}

func runInVM(ctx context.Context, bundleProg, invokeProg *goja.Program, inputJSON string) (result string, err error) {
	runCtx, cancel := context.WithTimeout(ctx, maxScriptDuration)
	defer cancel()

	vm := goja.New()
	stop := context.AfterFunc(runCtx, func() {
		vm.Interrupt(runCtx.Err())
	})
	defer stop()

	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("js runtime panic: %v", r)
		}
	}()

	if _, err := vm.RunProgram(bundleProg); err != nil {
		return "", classifyVMError(ctx, runCtx, "load solver", err)
	}
	if err := vm.Set("__ejs_input", inputJSON); err != nil {
		return "", fmt.Errorf("set solver input: %w", err)
	}
	val, err := vm.RunProgram(invokeProg)
	if err != nil {
		return "", classifyVMError(ctx, runCtx, "execute solver", err)
	}
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return "", errors.New("solver returned null or undefined")
	}
	return val.String(), nil
}

func classifyVMError(callerCtx, runCtx context.Context, stage string, err error) error {
	if callerCtx.Err() != nil {
		return callerCtx.Err()
	}
	if runCtx.Err() != nil {
		return fmt.Errorf("%s timed out after %s: %w", stage, maxScriptDuration, runCtx.Err())
	}
	return fmt.Errorf("%s: %w", stage, err)
}
