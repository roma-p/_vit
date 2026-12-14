package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"vit"
	"vit/internal/cli/clicore"
)

// Session serves the commands a program sends on in, one JSON-RPC 2.0 request per line, and answers each
// on out with its id. The commands run at once on one client: its caches (the tree index of each repo)
// stay between them. Every command is the user who started the session. It returns once in is closed and every command answered.
//
//	run    {"cwd": dir, "args": [command line]} -> {"exit": code, "stdout": text, "stderr": text}
//	cancel {"id": id of a run}, a notification: that command is cancelled
func Session(ctx context.Context, in io.Reader, out io.Writer) int {
	client, err := vit.NewClient(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err != nil {
		return clicore.ExitGeneralError
	}
	s := &session{client: client, out: out, running: map[string]context.CancelFunc{}, runCommand: Run}

	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 64*1024), sessionMaxLine)
	for lines.Scan() {
		s.handle(ctx, bytes.Clone(lines.Bytes()))
	}
	s.wg.Wait()
	return clicore.ExitSuccess
}

// sessionMaxLine is the longest request line a session reads.
const sessionMaxLine = 16 << 20

// -- FILE LOCAL -------------------------------------------------------------

type session struct {
	client     *vit.Client
	runCommand func(context.Context, Request) int // Run; a test replaces it
	wg         sync.WaitGroup

	outMu sync.Mutex // one answer written at a time, each on its own line
	out   io.Writer

	runningMu sync.Mutex
	running   map[string]context.CancelFunc // id of a run in progress -> its cancel
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type runParams struct {
	Cwd  string   `json:"cwd"`
	Args []string `json:"args"`
}

type runResult struct {
	Exit   int    `json:"exit"`
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
}

type cancelParams struct {
	ID json.RawMessage `json:"id"`
}

const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	rpcInternalError  = -32603
)

// handle reads one request: a run starts in its own goroutine, a cancel stops the run it names.
func (s *session) handle(ctx context.Context, line []byte) {
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		s.answer(rpcResponse{ID: json.RawMessage("null"), Error: &rpcError{rpcParseError, "not a JSON-RPC request: " + err.Error()}})
		return
	}
	isNotification := len(req.ID) == 0
	switch req.Method {
	case "run":
		if isNotification {
			s.answer(rpcResponse{ID: json.RawMessage("null"), Error: &rpcError{rpcInvalidRequest, "run takes an id, to answer it"}})
			return
		}
		var p runParams
		if err := json.Unmarshal(req.Params, &p); err != nil || len(p.Args) == 0 {
			s.answer(rpcResponse{ID: req.ID, Error: &rpcError{rpcInvalidParams, "run takes {cwd, args}, args not empty"}})
			return
		}
		s.run(ctx, req.ID, p)
	case "cancel":
		var p cancelParams
		if err := json.Unmarshal(req.Params, &p); err == nil {
			s.cancel(p.ID)
		}
	default:
		if !isNotification {
			s.answer(rpcResponse{ID: req.ID, Error: &rpcError{rpcMethodNotFound, "unknown method " + req.Method}})
		}
	}
}

// run runs one command in its own goroutine, cancellable by its id, and answers with its exit code and
// its output. An id already running is refused.
func (s *session) run(ctx context.Context, id json.RawMessage, p runParams) {
	runCtx, cancel := context.WithCancel(ctx)
	key := string(id)
	s.runningMu.Lock()
	_, isRunning := s.running[key]
	if !isRunning {
		s.running[key] = cancel
	}
	s.runningMu.Unlock()
	if isRunning {
		cancel()
		s.answer(rpcResponse{ID: id, Error: &rpcError{rpcInvalidRequest, "a run of id " + key + " is running already"}})
		return
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		defer s.forget(key)
		s.answer(s.runOne(runCtx, id, p))
	}()
}

// runOne runs one command. A panic answers an internal error: the session and its other commands go on.
func (s *session) runOne(ctx context.Context, id json.RawMessage, p runParams) (answer rpcResponse) {
	defer func() {
		if recovered := recover(); recovered != nil {
			answer = rpcResponse{ID: id, Error: &rpcError{rpcInternalError, fmt.Sprintf("vit failed: %v", recovered)}}
		}
	}()
	var stdout, stderr bytes.Buffer
	code := s.runCommand(ctx, Request{Args: p.Args, Dir: p.Cwd, Stdout: &stdout, Stderr: &stderr, Client: s.client})
	return rpcResponse{ID: id, Result: runResult{Exit: code, Stdout: stdout.String(), Stderr: stderr.String()}}
}

func (s *session) cancel(id json.RawMessage) {
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	if cancel := s.running[string(id)]; cancel != nil {
		cancel()
	}
}

func (s *session) forget(key string) {
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	delete(s.running, key)
}

func (s *session) answer(r rpcResponse) {
	r.JSONRPC = "2.0"
	s.write(r)
}

// write sends one message on its own line.
func (s *session) write(message any) {
	data, err := json.Marshal(message)
	if err != nil {
		return
	}
	s.outMu.Lock()
	defer s.outMu.Unlock()
	_, _ = s.out.Write(append(data, '\n'))
}
