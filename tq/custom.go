package tq

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/git-lfs/git-lfs/v3/errors"
	"github.com/git-lfs/git-lfs/v3/fs"
	"github.com/git-lfs/git-lfs/v3/tools"
	"github.com/git-lfs/git-lfs/v3/tr"

	"github.com/git-lfs/git-lfs/v3/subprocess"
	"github.com/rubyist/tracerx"
)

// Adapter for custom transfer via external process
type customAdapter struct {
	*adapterBase
	path                string
	args                string
	concurrent          bool
	originalConcurrency int
	standalone          bool
	serverConfig        map[string]interface{} // server-provided config for agent init
	pipelined           bool                   // negotiated from agent init response
	pctx                *pipelinedContext       // shared context in pipelined mode
}

// pipelinedContext is shared across all workers when the agent negotiates
// pipelined mode. A single process handles all transfers concurrently,
// with responses dispatched by OID.
type pipelinedContext struct {
	cmd          *subprocess.Cmd
	stdout       io.ReadCloser
	bufferedOut  *bufio.Reader
	stdin        io.WriteCloser
	errTracer    *traceWriter
	writeMu      sync.Mutex                                    // serialize stdin writes
	pendingMu    sync.Mutex                                    // guard pending map
	pending      map[string]chan *customAdapterResponseMessage  // OID → response channel
	readerDoneCh chan struct{}                                  // closed when reader exits
	readerErr    error                                         // set before readerDoneCh is closed
	activeCount  int32                                         // atomic, for shutdown coordination
}

// Struct to capture stderr and write to trace
type traceWriter struct {
	buf         bytes.Buffer
	processName string
}

func (t *traceWriter) Write(b []byte) (int, error) {
	n, err := t.buf.Write(b)
	t.Flush()
	return n, err
}
func (t *traceWriter) Flush() {
	var err error
	for err == nil {
		var s string
		s, err = t.buf.ReadString('\n')
		if len(s) > 0 {
			tracerx.Printf("xfer[%v]: %v", t.processName, strings.TrimSpace(s))
		}
	}
}

type customAdapterWorkerContext struct {
	workerNum   int
	cmd         *subprocess.Cmd
	stdout      io.ReadCloser
	bufferedOut *bufio.Reader
	stdin       io.WriteCloser
	errTracer   *traceWriter
}

type customAdapterInitRequest struct {
	Event               string                 `json:"event"`
	Operation           string                 `json:"operation"`
	Remote              string                 `json:"remote"`
	Concurrent          bool                   `json:"concurrent"`
	ConcurrentTransfers int                    `json:"concurrenttransfers"`
	SupportsPipelined   bool                   `json:"supportspipelined"`
	Config              map[string]interface{} `json:"config,omitempty"`
}

func NewCustomAdapterInitRequest(
	op string, remote string, concurrent bool, concurrentTransfers int, config map[string]interface{},
) *customAdapterInitRequest {
	return &customAdapterInitRequest{"init", op, remote, concurrent, concurrentTransfers, concurrent, config}
}

type customAdapterTransferRequest struct {
	// common between upload/download
	Event  string  `json:"event"`
	Oid    string  `json:"oid"`
	Size   int64   `json:"size"`
	Path   string  `json:"path,omitempty"`
	Action *Action `json:"action"`
}

func NewCustomAdapterUploadRequest(oid string, size int64, path string, action *Action) *customAdapterTransferRequest {
	return &customAdapterTransferRequest{"upload", oid, size, path, action}
}
func NewCustomAdapterDownloadRequest(oid string, size int64, action *Action) *customAdapterTransferRequest {
	return &customAdapterTransferRequest{"download", oid, size, "", action}
}

type customAdapterTerminateRequest struct {
	Event string `json:"event"`
}

func NewCustomAdapterTerminateRequest() *customAdapterTerminateRequest {
	return &customAdapterTerminateRequest{"terminate"}
}

// A common struct that allows all types of response to be identified
type customAdapterResponseMessage struct {
	Event          string       `json:"event"`
	Error          *ObjectError `json:"error"`
	Oid            string       `json:"oid"`
	Path           string       `json:"path,omitempty"` // always blank for upload
	BytesSoFar     int64        `json:"bytesSoFar"`
	BytesSinceLast int          `json:"bytesSinceLast"`
	Pipelined      bool         `json:"pipelined,omitempty"` // agent requests pipelined mode in init response
}

func (a *customAdapter) Begin(cfg AdapterConfig, cb ProgressCallback) error {
	a.originalConcurrency = cfg.ConcurrentTransfers()
	if a.concurrent {
		// Use common workers impl, but downgrade workers to number of processes
		return a.adapterBase.Begin(cfg, cb)
	}

	// If config says not to launch multiple processes, downgrade incoming value
	return a.adapterBase.Begin(&customAdapterConfig{AdapterConfig: cfg}, cb)
}

func (a *customAdapter) WorkerStarting(workerNum int) (interface{}, error) {
	// In pipelined mode, workers 1..N-1 share worker 0's process.
	// WorkerStarting is called sequentially from Begin(), so worker 0
	// always completes (including init negotiation) before worker 1 starts.
	if a.pipelined && a.pctx != nil {
		atomic.AddInt32(&a.pctx.activeCount, 1)
		a.Trace("xfer: pipelined worker %d sharing process for %q", workerNum, a.name)
		return a.pctx, nil
	}

	// Start a process per worker
	// If concurrent = false we have already dialled back workers to 1
	a.Trace("xfer: starting up custom transfer process %q for worker %d", a.name, workerNum)
	cmd, outp, inp, tracer, err := a.spawnProcess()
	if err != nil {
		return nil, err
	}
	// Set up buffered reader/writer since we operate on lines
	ctx := &customAdapterWorkerContext{workerNum, cmd, outp, bufio.NewReader(outp), inp, tracer}

	// send initiate message
	initReq := NewCustomAdapterInitRequest(
		a.getOperationName(), a.remote, a.concurrent, a.originalConcurrency, a.serverConfig,
	)
	// Only the first worker can negotiate pipelined mode. Subsequent
	// workers each get their own process and should not advertise the
	// capability, as pipelining can no longer be enabled at this point.
	if workerNum > 0 {
		initReq.SupportsPipelined = false
	}
	resp, err := a.exchangeMessage(ctx, initReq)
	if err != nil {
		a.abortWorkerProcess(ctx)
		return nil, err
	}
	if resp.Error != nil {
		a.abortWorkerProcess(ctx)
		return nil, errors.New(tr.Tr.Get("error initializing custom adapter %q worker %d: %v", a.name, workerNum, resp.Error))
	}

	// If the agent requests pipelined mode and we support concurrent
	// transfers, switch to pipelined mode. This only happens for worker 0.
	if resp.Pipelined && a.concurrent && workerNum == 0 {
		a.Trace("xfer: agent %q negotiated pipelined mode", a.name)
		a.pipelined = true
		pctx := &pipelinedContext{
			cmd:          cmd,
			stdout:       outp,
			bufferedOut:  ctx.bufferedOut,
			stdin:        inp,
			errTracer:    tracer,
			pending:      make(map[string]chan *customAdapterResponseMessage),
			readerDoneCh: make(chan struct{}),
			activeCount:  1,
		}
		a.pctx = pctx
		go a.pipelinedReader()
		return pctx, nil
	}

	a.Trace("xfer: started custom adapter process %q for worker %d OK", a.path, workerNum)

	// Save this process context and use in future callbacks
	return ctx, nil
}

// spawnProcess starts the custom transfer process and returns its I/O handles.
func (a *customAdapter) spawnProcess() (*subprocess.Cmd, io.ReadCloser, io.WriteCloser, *traceWriter, error) {
	cmdName, cmdArgs := subprocess.FormatForShell(subprocess.ShellQuoteSingle(a.path), a.args)
	cmd, err := subprocess.ExecCommand(cmdName, cmdArgs...)
	if err != nil {
		return nil, nil, nil, nil, errors.New(tr.Tr.Get("failed to find custom transfer command %q remote: %v", a.path, err))
	}
	outp, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, nil, nil, errors.New(tr.Tr.Get("failed to get stdout for custom transfer command %q remote: %v", a.path, err))
	}
	inp, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, nil, errors.New(tr.Tr.Get("failed to get stdin for custom transfer command %q remote: %v", a.path, err))
	}
	tracer := &traceWriter{}
	tracer.processName = filepath.Base(a.path)
	cmd.Stderr = tracer
	if err = cmd.Start(); err != nil {
		return nil, nil, nil, nil, errors.New(tr.Tr.Get("failed to start custom transfer command %q remote: %v", a.path, err))
	}
	return cmd, outp, inp, tracer, nil
}

func (a *customAdapter) getOperationName() string {
	if a.direction == Download {
		return "download"
	}
	return "upload"
}

// sendMessage sends a JSON message to the custom adapter process
func (a *customAdapter) sendMessage(ctx *customAdapterWorkerContext, req interface{}) error {
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	a.Trace("xfer: Custom adapter worker %d sending message: %v", ctx.workerNum, string(b))
	// Line oriented JSON
	b = append(b, '\n')
	_, err = ctx.stdin.Write(b)
	return err
}

func (a *customAdapter) readResponse(ctx *customAdapterWorkerContext) (*customAdapterResponseMessage, error) {
	line, err := ctx.bufferedOut.ReadString('\n')
	if err != nil {
		return nil, err
	}
	a.Trace("xfer: Custom adapter worker %d received response: %v", ctx.workerNum, strings.TrimSpace(line))
	resp := &customAdapterResponseMessage{}
	err = json.Unmarshal([]byte(line), resp)
	return resp, err
}

// exchangeMessage sends a message to a process and reads a response if resp != nil
// Only fatal errors to communicate return an error, errors may be embedded in reply
func (a *customAdapter) exchangeMessage(ctx *customAdapterWorkerContext, req interface{}) (*customAdapterResponseMessage, error) {
	err := a.sendMessage(ctx, req)
	if err != nil {
		return nil, err
	}
	return a.readResponse(ctx)
}

// pipelinedReader reads all responses from the shared process stdout and
// dispatches them to the per-OID channels registered in pending.
func (a *customAdapter) pipelinedReader() {
	defer func() {
		// On exit, close all pending channels to unblock DoTransfer goroutines
		a.pctx.pendingMu.Lock()
		for oid, ch := range a.pctx.pending {
			close(ch)
			delete(a.pctx.pending, oid)
		}
		a.pctx.pendingMu.Unlock()
		close(a.pctx.readerDoneCh)
	}()

	for {
		line, err := a.pctx.bufferedOut.ReadString('\n')
		if err != nil {
			a.pctx.readerErr = err
			return
		}

		resp := &customAdapterResponseMessage{}
		if err := json.Unmarshal([]byte(line), resp); err != nil {
			a.pctx.readerErr = err
			return
		}

		a.Trace("xfer: pipelined reader received: %v", strings.TrimSpace(line))

		a.pctx.pendingMu.Lock()
		ch, ok := a.pctx.pending[resp.Oid]
		a.pctx.pendingMu.Unlock()

		if !ok {
			a.Trace("xfer: pipelined reader: no pending transfer for OID %s, ignoring", resp.Oid)
			continue
		}

		ch <- resp
	}
}

func (a *customAdapter) registerPending(oid string) chan *customAdapterResponseMessage {
	ch := make(chan *customAdapterResponseMessage, 10)
	a.pctx.pendingMu.Lock()
	a.pctx.pending[oid] = ch
	a.pctx.pendingMu.Unlock()
	return ch
}

func (a *customAdapter) unregisterPending(oid string) {
	a.pctx.pendingMu.Lock()
	delete(a.pctx.pending, oid)
	a.pctx.pendingMu.Unlock()
}

func (a *customAdapter) sendMessagePipelined(req interface{}) error {
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	a.Trace("xfer: pipelined sending message: %v", string(b))
	b = append(b, '\n')
	a.pctx.writeMu.Lock()
	_, err = a.pctx.stdin.Write(b)
	a.pctx.writeMu.Unlock()
	return err
}

// shutdownWorkerProcess terminates gracefully a custom adapter process
// returns an error if it couldn't shut down gracefully (caller may abortWorkerProcess)
func (a *customAdapter) shutdownWorkerProcess(ctx *customAdapterWorkerContext) error {
	defer ctx.errTracer.Flush()

	a.Trace("xfer: Shutting down adapter worker %d", ctx.workerNum)

	finishChan := make(chan error, 1)
	go func() {
		termReq := NewCustomAdapterTerminateRequest()
		err := a.sendMessage(ctx, termReq)
		if err != nil {
			finishChan <- err
		}
		ctx.stdin.Close()
		ctx.stdout.Close()
		finishChan <- ctx.cmd.Wait()
	}()
	select {
	case err := <-finishChan:
		return err
	case <-time.After(30 * time.Second):
		return errors.New(tr.Tr.Get("timeout while shutting down worker process %d", ctx.workerNum))
	}
}

// abortWorkerProcess terminates & aborts untidily, most probably breakdown of comms or internal error
func (a *customAdapter) abortWorkerProcess(ctx *customAdapterWorkerContext) {
	a.Trace("xfer: Aborting worker process: %d", ctx.workerNum)
	ctx.stdin.Close()
	ctx.stdout.Close()
	ctx.cmd.Process.Kill()
}
func (a *customAdapter) WorkerEnding(workerNum int, ctx interface{}) {
	if a.pipelined {
		pctx, ok := ctx.(*pipelinedContext)
		if !ok {
			tracerx.Printf("Context object for pipelined transfer %q was of the wrong type", a.name)
			return
		}
		if atomic.AddInt32(&pctx.activeCount, -1) == 0 {
			a.shutdownPipelinedProcess(pctx)
		}
		return
	}

	customCtx, ok := ctx.(*customAdapterWorkerContext)
	if !ok {
		tracerx.Printf("Context object for custom transfer %q was of the wrong type", a.name)
		return
	}

	err := a.shutdownWorkerProcess(customCtx)
	if err != nil {
		tracerx.Printf("xfer: error finishing up custom transfer process %q worker %d, aborting: %v", a.path, customCtx.workerNum, err)
		a.abortWorkerProcess(customCtx)
	}
}

func (a *customAdapter) shutdownPipelinedProcess(pctx *pipelinedContext) {
	defer pctx.errTracer.Flush()
	a.Trace("xfer: shutting down pipelined adapter process for %q", a.name)

	finishChan := make(chan error, 1)
	go func() {
		termReq := NewCustomAdapterTerminateRequest()
		pctx.writeMu.Lock()
		b, _ := json.Marshal(termReq)
		b = append(b, '\n')
		_, err := pctx.stdin.Write(b)
		pctx.writeMu.Unlock()
		if err != nil {
			finishChan <- err
			return
		}
		pctx.stdin.Close()
		pctx.stdout.Close()
		finishChan <- pctx.cmd.Wait()
	}()
	select {
	case err := <-finishChan:
		if err != nil {
			tracerx.Printf("xfer: error shutting down pipelined process for %q: %v", a.name, err)
		}
	case <-time.After(30 * time.Second):
		tracerx.Printf("xfer: timeout shutting down pipelined process for %q, killing", a.name)
		pctx.stdin.Close()
		pctx.stdout.Close()
		pctx.cmd.Process.Kill()
	}
}

func (a *customAdapter) DoTransfer(ctx interface{}, t *Transfer, cb ProgressCallback, authOkFunc func()) error {
	if ctx == nil {
		return errors.New(tr.Tr.Get("custom transfer %q was not properly initialized, see previous errors", a.name))
	}

	if a.pipelined {
		return a.doTransferPipelined(ctx, t, cb, authOkFunc)
	}
	return a.doTransferClassic(ctx, t, cb, authOkFunc)
}

func (a *customAdapter) doTransferClassic(ctx interface{}, t *Transfer, cb ProgressCallback, authOkFunc func()) error {
	customCtx, ok := ctx.(*customAdapterWorkerContext)
	if !ok {
		return errors.New(tr.Tr.Get("context object for custom transfer %q was of the wrong type", a.name))
	}
	var authCalled bool

	rel, err := t.Rel(a.getOperationName())
	if err != nil {
		return err
	}
	if rel == nil && !a.standalone {
		return errors.New(tr.Tr.Get("Object %s not found on the server.", t.Oid))
	}
	var req *customAdapterTransferRequest
	if a.direction == Upload {
		req = NewCustomAdapterUploadRequest(t.Oid, t.Size, t.Path, rel)
	} else {
		req = NewCustomAdapterDownloadRequest(t.Oid, t.Size, rel)
	}
	if err = a.sendMessage(customCtx, req); err != nil {
		return err
	}

	// 1..N replies (including progress & one of download / upload)
	var complete bool
	for !complete {
		resp, err := a.readResponse(customCtx)
		if err != nil {
			return err
		}
		var wasAuthOk bool
		switch resp.Event {
		case "progress":
			// Progress
			if resp.Oid != t.Oid {
				return errors.New(tr.Tr.Get("unexpected OID %q in response, expecting %q", resp.Oid, t.Oid))
			}
			if cb != nil {
				cb(t.Name, t.Size, resp.BytesSoFar, resp.BytesSinceLast)
			}
			wasAuthOk = resp.BytesSoFar > 0
		case "complete":
			// Download/Upload complete
			if resp.Oid != t.Oid {
				return errors.New(tr.Tr.Get("unexpected OID %q in response, expecting %q", resp.Oid, t.Oid))
			}
			if resp.Error != nil {
				return errors.New(tr.Tr.Get("error transferring %q: %v", t.Oid, resp.Error))
			}
			if a.direction == Download {
				// So we don't have to blindly trust external providers, check SHA
				if err = tools.VerifyFileHash(t.Oid, resp.Path); err != nil {
					return errors.New(tr.Tr.Get("downloaded file failed checks: %v", err))
				}
				// Move file to final location
				if err = tools.RenameFileCopyPermissions(resp.Path, t.Path); err != nil {
					return errors.New(tr.Tr.Get("failed to copy downloaded file: %v", err))
				}
			} else if a.direction == Upload {
				if err = verifyUpload(a.apiClient, a.remote, t); err != nil {
					return err
				}
			}
			wasAuthOk = true
			complete = true
		default:
			return errors.New(tr.Tr.Get("invalid message %q from custom adapter %q", resp.Event, a.name))
		}
		// Fall through from both progress and completion messages
		// Call auth on first progress or success to free up other workers
		if wasAuthOk && authOkFunc != nil && !authCalled {
			authOkFunc()
			authCalled = true
		}
	}

	return nil
}

func (a *customAdapter) doTransferPipelined(ctx interface{}, t *Transfer, cb ProgressCallback, authOkFunc func()) error {
	if _, ok := ctx.(*pipelinedContext); !ok {
		return errors.New(tr.Tr.Get("context object for pipelined transfer %q was of the wrong type", a.name))
	}
	var authCalled bool

	rel, err := t.Rel(a.getOperationName())
	if err != nil {
		return err
	}
	if rel == nil && !a.standalone {
		return errors.New(tr.Tr.Get("Object %s not found on the server.", t.Oid))
	}

	var req *customAdapterTransferRequest
	if a.direction == Upload {
		req = NewCustomAdapterUploadRequest(t.Oid, t.Size, t.Path, rel)
	} else {
		req = NewCustomAdapterDownloadRequest(t.Oid, t.Size, rel)
	}

	// Register to receive responses for this OID
	respCh := a.registerPending(t.Oid)
	defer a.unregisterPending(t.Oid)

	// Send request (serialized via mutex)
	if err = a.sendMessagePipelined(req); err != nil {
		return err
	}

	// Wait for responses on our per-OID channel
	var complete bool
	for !complete {
		select {
		case resp, ok := <-respCh:
			if !ok {
				// Channel closed = reader goroutine exited
				if a.pctx.readerErr != nil {
					return errors.New(tr.Tr.Get("pipelined reader error for %q: %v", a.name, a.pctx.readerErr))
				}
				return errors.New(tr.Tr.Get("pipelined reader for %q closed unexpectedly", a.name))
			}

			var wasAuthOk bool
			switch resp.Event {
			case "progress":
				if cb != nil {
					cb(t.Name, t.Size, resp.BytesSoFar, resp.BytesSinceLast)
				}
				wasAuthOk = resp.BytesSoFar > 0
			case "complete":
				if resp.Error != nil {
					return errors.New(tr.Tr.Get("error transferring %q: %v", t.Oid, resp.Error))
				}
				if a.direction == Download {
					if err = tools.VerifyFileHash(t.Oid, resp.Path); err != nil {
						return errors.New(tr.Tr.Get("downloaded file failed checks: %v", err))
					}
					if err = tools.RenameFileCopyPermissions(resp.Path, t.Path); err != nil {
						return errors.New(tr.Tr.Get("failed to copy downloaded file: %v", err))
					}
				} else if a.direction == Upload {
					if err = verifyUpload(a.apiClient, a.remote, t); err != nil {
						return err
					}
				}
				wasAuthOk = true
				complete = true
			default:
				return errors.New(tr.Tr.Get("invalid message %q from custom adapter %q", resp.Event, a.name))
			}
			if wasAuthOk && authOkFunc != nil && !authCalled {
				authOkFunc()
				authCalled = true
			}

		case <-a.pctx.readerDoneCh:
			return errors.New(tr.Tr.Get("pipelined reader error for %q: %v", a.name, a.pctx.readerErr))
		}
	}

	return nil
}

func newCustomAdapter(f *fs.Filesystem, name string, dir Direction, path, args string, concurrent, standalone bool) *customAdapter {
	c := &customAdapter{
		adapterBase:         newAdapterBase(f, name, dir, nil),
		path:                path,
		args:                args,
		concurrent:          concurrent,
		originalConcurrency: 3,
		standalone:          standalone,
	}
	// self implements impl
	c.transferImpl = c
	return c
}

const (
	standaloneFileName = "lfs-standalone-file"
)

func configureDefaultCustomAdapters(git Env, m *concreteManifest) {
	newfunc := func(name string, dir Direction) Adapter {
		standalone := m.standaloneTransferAgent != ""
		return newCustomAdapter(m.fs, standaloneFileName, dir, "git-lfs", "standalone-file", false, standalone)
	}
	m.RegisterNewAdapterFunc(standaloneFileName, Download, newfunc)
	m.RegisterNewAdapterFunc(standaloneFileName, Upload, newfunc)
}

// Initialise custom adapters based on current config
func configureCustomAdapters(git Env, m *concreteManifest) {
	configureDefaultCustomAdapters(git, m)

	pathRegex := regexp.MustCompile(`lfs.customtransfer.([^.]+).path`)
	for k, _ := range git.All() {
		match := pathRegex.FindStringSubmatch(k)
		if match == nil {
			continue
		}

		name := match[1]
		path, _ := git.Get(k)
		// retrieve other values
		args, _ := git.Get(fmt.Sprintf("lfs.customtransfer.%s.args", name))
		concurrent := git.Bool(fmt.Sprintf("lfs.customtransfer.%s.concurrent", name), true)
		direction, _ := git.Get(fmt.Sprintf("lfs.customtransfer.%s.direction", name))
		if len(direction) == 0 {
			direction = "both"
		} else {
			direction = strings.ToLower(direction)
		}

		// Separate closure for each since we need to capture vars above
		newfunc := func(name string, dir Direction) Adapter {
			standalone := m.standaloneTransferAgent != ""
			return newCustomAdapter(m.fs, name, dir, path, args, concurrent, standalone)
		}

		if direction == "download" || direction == "both" {
			m.RegisterNewAdapterFunc(name, Download, newfunc)
		}
		if direction == "upload" || direction == "both" {
			m.RegisterNewAdapterFunc(name, Upload, newfunc)
		}
	}
}

type customAdapterConfig struct {
	AdapterConfig
}

func (c *customAdapterConfig) ConcurrentTransfers() int {
	return 1
}
