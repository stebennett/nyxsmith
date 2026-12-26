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
	grew  func([]Process)
}

type process struct {
	parent  int
	started string
}

func newTree(root int, grew func([]Process)) *tree {
	t := &tree{known: map[int]string{}, grew: grew}
	t.known[root] = processes()[root].started
	t.report()
	return t
}

// report passes on every known process.
func (t *tree) report() {
	if t.grew == nil {
		return
	}
	var all []Process
	for pid, started := range t.known {
		all = append(all, Process{pid, started})
	}
	t.grew(all)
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
	found := false
	for grew := true; grew; {
		grew = false
		for pid, p := range all {
			if !ours(pid) && ours(p.parent) {
				t.known[pid] = p.started
				grew, found = true, true
			}
		}
	}
	if found {
		t.report()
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

// Follow tracks a process and everything it starts, until the returned function
// ends them all.
func Follow(pid int) (end func()) {
	t, stop := newTree(pid, nil), make(chan struct{})
	var scans sync.WaitGroup
	scans.Go(func() {
		for {
			select {
			case <-time.After(closeScan):
				t.scan()
			case <-stop:
				return
			}
		}
	})
	return func() {
		close(stop)
		scans.Wait()
		t.kill()
	}
}
