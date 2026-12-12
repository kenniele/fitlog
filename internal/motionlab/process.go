package motionlab

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

type workerInput struct {
	Input   string          `json:"input"`
	Output  string          `json:"output"`
	Stage   string          `json:"stage"`
	Assets  string          `json:"assets"`
	Options json.RawMessage `json:"options"`
}
type workerProcess struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Scanner
}

func (w *workerProcess) start(assets string) error {
	python := os.Getenv("MOTION_LAB_PYTHON")
	if python == "" {
		python = "python3"
	}
	cmd := exec.Command(python, "-u", "-m", "motionlab.worker") // #nosec G702 -- interpreter is set by the deployment; arguments are constant and no shell is used.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Only the Go report stage needs provider credentials. Keep all other FitLog
	// and database secrets out of the media decoder's environment.
	cmd.Env = []string{"OMP_NUM_THREADS=2", "OPENBLAS_NUM_THREADS=1", "PYTHONDONTWRITEBYTECODE=1", "MOTION_LAB_ROOT=" + filepath.Dir(assets)}
	for _, key := range []string{"PATH", "LANG", "TMPDIR", "MPLCONFIGDIR", "XDG_CACHE_HOME", "MOTION_LAB_MODEL", "MOTION_LAB_FPS", "MOTION_LAB_MAX_BYTES", "MOTION_LAB_MAX_SECONDS"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return err
	}
	if err = cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()
		return err
	}
	w.cmd = cmd
	w.stdin = in
	w.stdout = bufio.NewScanner(out)
	w.stdout.Buffer(make([]byte, 4096), 128<<10)
	return nil
}
func (w *workerProcess) stop() {
	if w.cmd == nil {
		return
	}
	_ = syscall.Kill(-w.cmd.Process.Pid, syscall.SIGKILL)
	_ = w.stdin.Close()
	_ = w.cmd.Wait()
	w.cmd = nil
}
func (w *workerProcess) run(ctx context.Context, req workerInput, publish func(event) error) (last event, err error) {
	if w.cmd == nil {
		if err = w.start(req.Assets); err != nil {
			return last, err
		}
	}
	// Cancellation, lease loss and shutdown also terminate child FFmpeg processes.
	pid := w.cmd.Process.Pid
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = syscall.Kill(-pid, syscall.SIGKILL); close(interrupted) })
	defer func() {
		if !stop() {
			<-interrupted
			err = ctx.Err()
		}
		if err != nil {
			w.stop()
		}
	}()
	if err = json.NewEncoder(w.stdin).Encode(req); err != nil {
		return last, err
	}
	for w.stdout.Scan() {
		var e event
		if err = json.Unmarshal(w.stdout.Bytes(), &e); err != nil {
			return last, err
		}
		if e.Done {
			return e, nil
		}
		if err = publish(e); err != nil {
			return last, err
		}
	}
	if err = w.stdout.Err(); err == nil {
		err = errors.New("worker closed protocol stream")
	}
	return last, err
}
