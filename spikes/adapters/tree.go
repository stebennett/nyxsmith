package adapters

import (
	"bufio"
	"bytes"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	scanEvery  = time.Second            // while the agent runs, in case it crashes
	closeScan  = 100 * time.Millisecond // while the agent is ending
	killRounds = 50
)

// tree follows every process that an agent starts. Agents run shell commands in
// sessions of their own, which a signal to the agent's process group misses.
// Once the agent has gone nothing links those commands to it, so they must be
// found while it runs.
type tree struct {
	mu    sync.Mutex
	known map[int]string // start time by process ID, as IDs are reused
}

type process struct {
	parent  int
	started string
}

func newTree(root int) *tree {
	t := &tree{known: map[int]string{}}
	t.known[root] = processes()[root].started
	return t
}

// processes lists every process. The list is empty if ps fails.
func processes() map[int]process {
	cmd := exec.Command("/bin/ps", "-axo", "pid=,ppid=,lstart=")
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	all := map[int]process{}
	for lines := bufio.NewScanner(bytes.NewReader(out)); lines.Scan(); {
		f := strings.Fields(lines.Text())
		if len(f) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		parent, err2 := strconv.Atoi(f[1])
		if err1 == nil && err2 == nil {
			all[pid] = process{parent, strings.Join(f[2:], " ")}
		}
	}
	return all
}

// scan adds new descendants and returns the known processes that are running.
func (t *tree) scan() []int {
	all := processes()
	t.mu.Lock()
	defer t.mu.Unlock()
	ours := func(pid int) bool {
		started, ok := t.known[pid]
		return ok && started == all[pid].started
	}
	for grew := true; grew; {
		grew = false
		for pid, p := range all {
			if !ours(pid) && ours(p.parent) {
				t.known[pid] = p.started
				grew = true
			}
		}
	}
	var running []int
	for pid := range t.known {
		if _, ok := all[pid]; ok && ours(pid) {
			running = append(running, pid)
		}
	}
	return running
}

// kill ends every known process and anything they start meanwhile.
func (t *tree) kill() {
	for range killRounds {
		running := t.scan()
		if len(running) == 0 {
			return
		}
		for _, pid := range running {
			_ = syscall.Kill(pid, syscall.SIGKILL) // fails only if it has gone
		}
		time.Sleep(20 * time.Millisecond)
	}
}
