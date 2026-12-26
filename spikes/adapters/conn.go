package adapters

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
)

const (
	maxMessage  = 1 << 20         // bytes in one protocol line
	maxStderr   = 8 << 10         // bytes of diagnostics kept
	closeGrace  = 3 * time.Second // for an agent to save its session
	outputGrace = time.Second     // for output held open by the agent's own children
)

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// tail keeps the last bytes written to it.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if extra := len(t.b) - maxStderr; extra > 0 {
		t.b = append([]byte(nil), t.b[extra:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}

// conn is a JSON-RPC connection to an agent process, with one message per line.
// The process leads its own group, so ending it also ends its children.
type conn struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr tail
	handle func(message) // called in order for each request and notification
	done   chan struct{} // closed once the process, its output and its commands have ended
	tree   *tree

	writeMu sync.Mutex

	mu      sync.Mutex
	nextID  int
	pending map[string]chan message
	broken  error // the first protocol error
}

func dial(command, env []string, dir string, handle func(message), onProcesses func([]Process)) (*conn, error) {
	c := &conn{cmd: exec.Command(command[0], command[1:]...), handle: handle,
		done: make(chan struct{}), pending: map[string]chan message{}}
	c.cmd.Dir, c.cmd.Env, c.cmd.Stderr = dir, env, &c.stderr
	c.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.cmd.WaitDelay = outputGrace
	stdin, err := c.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	c.stdin = stdin
	// A plain pipe lets Wait return while a child still holds the output open.
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	c.cmd.Stdout = w
	if err := c.cmd.Start(); err != nil {
		return nil, errors.Join(fmt.Errorf("start agent: %w", err), r.Close(), w.Close())
	}
	_ = w.Close() // the child has its own copy
	c.tree = newTree(c.cmd.Process.Pid, onProcesses)
	ended, exited := make(chan struct{}), make(chan struct{})
	go func() {
		for {
			select {
			case <-time.After(scanEvery):
				c.tree.scan()
			case <-ended:
				return
			}
		}
	}()
	go func() {
		_ = c.cmd.Wait() // the exit code adds nothing: an exit always ends the connection
		close(ended)
		_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL) // the rest of its group
		c.tree.kill()                                         // commands in groups of their own
		close(exited)
	}()
	go func() {
		c.read(r)
		_ = r.Close()
		<-exited
		close(c.done)
	}()
	return c, nil
}

// kill ends the agent at once. The agent is stopped first, so that it cannot
// start a command between the scan and its end. Signals fail only if it has gone.
func (c *conn) kill() {
	_ = syscall.Kill(c.cmd.Process.Pid, syscall.SIGSTOP)
	c.tree.scan()
	_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
}

// close asks the agent to stop by ending its input, then kills it.
func (c *conn) close() {
	c.tree.scan() // before the agent can end
	_ = c.stdin.Close()
	grace := time.After(closeGrace)
	for {
		select {
		case <-c.done:
			return
		case <-time.After(closeScan):
			c.tree.scan()
		case <-grace:
			c.kill()
			<-c.done
			return
		}
	}
}

func (c *conn) fail(err error) {
	c.mu.Lock()
	if c.broken == nil {
		c.broken = err
	}
	c.mu.Unlock()
	c.kill()
}

func (c *conn) read(r io.Reader) {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := readLine(br)
		if errors.Is(err, ErrProtocol) {
			c.fail(err)
			return
		}
		if err != nil {
			return // the output ended
		}
		var m message
		if err := json.Unmarshal(line, &m); err != nil || m.JSONRPC != "2.0" {
			c.fail(fmt.Errorf("%w: invalid message", ErrProtocol))
			return
		}
		if m.Method != "" {
			c.handle(m)
			continue
		}
		c.mu.Lock()
		if ch := c.pending[string(m.ID)]; ch != nil {
			ch <- m // buffered
			delete(c.pending, string(m.ID))
		}
		c.mu.Unlock()
	}
}

func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > maxMessage {
			return nil, fmt.Errorf("%w: message over %d bytes", ErrProtocol, maxMessage)
		}
		line = append(line, part...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return bytes.TrimSpace(line), err
		}
	}
}

func (c *conn) send(m message) error {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := c.stdin.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("%w: %v", ErrExited, err)
	}
	return nil
}

func (c *conn) notify(method string, params any) error {
	b, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.send(message{Method: method, Params: b})
}

func (c *conn) call(ctx context.Context, method string, params, into any) error {
	b, err := json.Marshal(params)
	if err != nil {
		return err
	}
	ch := make(chan message, 1)
	c.mu.Lock()
	c.nextID++
	id := strconv.Itoa(c.nextID)
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	if err := c.send(message{ID: json.RawMessage(id), Method: method, Params: b}); err != nil {
		<-c.done // so that a protocol error is reported as the cause
		return c.ended()
	}
	var m message
	select {
	case m = <-ch:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		select {
		case m = <-ch: // the reply arrived just before the end
		default:
			return c.ended()
		}
	}
	if m.Error != nil {
		return classify(m.Error)
	}
	if into == nil || len(m.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(m.Result, into); err != nil {
		return fmt.Errorf("%w: unexpected result for %s", ErrProtocol, method)
	}
	return nil
}

// ended explains why the connection closed.
func (c *conn) ended() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.broken != nil {
		return c.broken
	}
	return ErrExited
}
