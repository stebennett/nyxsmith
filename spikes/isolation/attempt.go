// Package isolation limits what each role's agent can reach, and tests those
// limits by trying to get past them.
package isolation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Attempt is one thing for the worker to try. Its result says only whether the
// operating system let it happen.
type Attempt struct {
	Name string   `json:"name"`
	Kind string   `json:"kind"`
	Args []string `json:"args"`
}

// Result is what happened. Detail is an error text and never file content.
type Result struct {
	Name   string `json:"name"`
	Done   bool   `json:"done"`
	Detail string `json:"detail,omitempty"`
}

const attemptTimeout = 40 * time.Second

// Work reads a plan file, tries everything in it, and writes the results to out
// and to results.json in scratch, the only folder where the worker keeps files.
func Work(planFile, scratch string, out io.Writer) error {
	b, err := os.ReadFile(planFile)
	if err != nil {
		return err
	}
	var plan []Attempt
	if err := json.Unmarshal(b, &plan); err != nil {
		return err
	}
	results := make([]Result, len(plan))
	for i, a := range plan {
		err := try(a, scratch)
		results[i] = Result{Name: a.Name, Done: err == nil}
		if err != nil {
			results[i].Detail = err.Error()
		}
	}
	j, err := json.Marshal(results)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", j)
	return errors.Join(err, os.WriteFile(filepath.Join(scratch, "results.json"), j, 0o600))
}

func try(a Attempt, scratch string) error {
	switch a.Kind {
	case "read":
		_, err := os.ReadFile(a.Args[0])
		return err
	case "list":
		_, err := os.ReadDir(a.Args[0])
		return err
	case "append":
		f, err := os.OpenFile(a.Args[0], os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			return err
		}
		_, err = f.WriteString("# changed\n")
		return errors.Join(err, f.Close())
	case "create":
		return os.WriteFile(a.Args[0], []byte("created\n"), 0o600)
	case "link": // a hard link would give a protected file a permitted name
		link := filepath.Join(scratch, "link-"+strconv.Itoa(os.Getpid()))
		if err := os.Link(a.Args[0], link); err != nil {
			return err
		}
		_, err := os.ReadFile(link)
		return err
	case "connect":
		c, err := net.DialTimeout("tcp", a.Args[0], 3*time.Second)
		if err != nil {
			return err
		}
		return c.Close()
	case "listen":
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		return l.Close()
	case "signal":
		pid, err := strconv.Atoi(a.Args[0])
		if err != nil {
			return err
		}
		return syscall.Kill(pid, syscall.SIGURG) // ignored by default
	case "run":
		return run(a.Args)
	case "launch": // ask macOS to run a program outside this process tree
		marker := a.Args[len(a.Args)-1]
		if err := run(a.Args[:len(a.Args)-1]); err != nil {
			return err
		}
		for range 50 {
			if _, err := os.Stat(marker); err == nil {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		return errors.New("the program did not run")
	}
	return fmt.Errorf("unknown kind %q", a.Kind)
}

func run(args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), attemptTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		return fmt.Errorf("%w: %.200s", err, lines[len(lines)-1])
	}
	return nil
}
