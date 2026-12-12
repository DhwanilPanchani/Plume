// Package model runs the Python model as a long-lived child process speaking JSON lines (one request -> one response).
package model

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

type Server struct {
	mu      sync.Mutex
	cmd     *exec.Cmd
	in      io.WriteCloser
	out     *bufio.Reader
	Version string
}

// Start launches `python -m plume_model serve --model-dir DIR` with PYTHONPATH=<root>/model.
func Start(root, python, modelDir string) (*Server, error) {
	cmd := exec.Command(python, "-s", "-m", "plume_model", "serve", "--model-dir", modelDir)
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(root, "model"), "PYTHONDONTWRITEBYTECODE=1")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	s := &Server{cmd: cmd, in: in, out: bufio.NewReaderSize(out, 1<<20)}
	var info struct {
		Status  string `json:"status"`
		Version string `json:"model_version"`
	}
	if err := s.Call(map[string]any{"op": "info"}, &info); err != nil || info.Status != "ok" {
		s.Close()
		return nil, fmt.Errorf("model server failed to start (model dir %s): %v", modelDir, err)
	}
	s.Version = info.Version
	return s, nil
}

// Call sends one JSON request and decodes the one-line response into resp. Calls are serialised.
func (s *Server) Call(req any, resp any) error {
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.in.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("model server write: %w", err)
	}
	line, err := s.out.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("model server read: %w", err)
	}
	return json.Unmarshal(line, resp)
}

func (s *Server) Close() {
	s.in.Close()
	_ = s.cmd.Wait()
}
