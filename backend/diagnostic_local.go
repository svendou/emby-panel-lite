package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

// Only the service account (root in the systemd installer) may access this
// diagnostic-only socket. Never mount the panel mux or listen on TCP here.
func (d *playbackDiagnostics) listenLocal(dir string, life *serviceLife) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	path := filepath.Join(dir, "diagnostics.sock")
	ln, err := listenDiagnosticSocket(path)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: http.HandlerFunc(d.api), ReadTimeout: 4 * time.Second, WriteTimeout: 4 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 4096}
	go life.serve(srv, ln)
	return nil
}

func listenDiagnosticSocket(path string) (net.Listener, error) {
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("诊断路径已被占用")
		}
		c, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			c.Close()
			return nil, errors.New("诊断服务已启动")
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, err
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func diagnosticsCommand(dir string, args []string) error {
	if len(args) != 1 {
		return errors.New("用法: --diagnostics start|status|stop|clear")
	}
	action := args[0]
	var body io.Reader
	method := "GET"
	switch action {
	case "start", "stop", "clear":
		method = "POST"
		payload, _ := json.Marshal(map[string]string{"action": action})
		body = bytes.NewReader(payload)
	case "status":
	default:
		return errors.New("用法: --diagnostics start|status|stop|clear")
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(dir, "diagnostics.sock"))
	}}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: 5 * time.Second}
	req, err := http.NewRequest(method, "http://localhost/diagnostics", body)
	if err != nil {
		return err
	}
	req.Header.Set("X-Panel-Action", "diagnostics")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("无法连接本机诊断服务，请检查服务状态和 DATA_DIR: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	_, err = io.Copy(os.Stdout, resp.Body)
	return err
}
