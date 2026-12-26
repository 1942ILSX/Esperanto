package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/1942ILSX/Esperanto/internal/filelock"
	rt "github.com/1942ILSX/Esperanto/internal/runtime"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
)

var (
	chaosBinOnce sync.Once
	chaosBinDir  string
	chaosBinPath string
	chaosBinErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if chaosBinDir != "" {
		_ = os.RemoveAll(chaosBinDir)
	}
	os.Exit(code)
}

func buildChaosBinary(t *testing.T) string {
	t.Helper()
	chaosBinOnce.Do(func() {
		chaosBinDir, chaosBinErr = os.MkdirTemp("", "esperanto-chaos-bin-*")
		if chaosBinErr != nil {
			return
		}
		name := "esperanto"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		chaosBinPath = filepath.Join(chaosBinDir, name)

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()

		cmd := exec.CommandContext(ctx, "go", "build", "-o", chaosBinPath, ".")
		out, err := cmd.CombinedOutput()
		if err != nil {
			chaosBinErr = fmt.Errorf("go build esperanto failed: %w\n%s", err, string(out))
		}
	})
	if chaosBinErr != nil {
		t.Fatal(chaosBinErr)
	}
	return chaosBinPath
}

type doctorEnvelope struct {
	SchemaVersion int                 `json:"schema_version"`
	Op            string              `json:"op"`
	Report        sqlite.DoctorReport `json:"report"`
}

func runDoctorJSON(t *testing.T, bin, home, project string) doctorEnvelope {
	t.Helper()
	out := mustRunOK(t, bin, home, "", "--project", project, "doctor", "--json")
	var env doctorEnvelope
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("doctor --json invalid JSON: %v\n%s", err, out)
	}
	return env
}

func findDoctorCheck(report sqlite.DoctorReport, name string) (sqlite.DoctorCheck, bool) {
	for _, c := range report.Checks {
		if c.Name == name {
			return c, true
		}
	}
	return sqlite.DoctorCheck{}, false
}

func startServeSubprocess(t *testing.T, bin, home, project string) (cmd *exec.Cmd, stdout, stderr *bytes.Buffer, epPath, lockPath string, wait func() error) {
	t.Helper()
	runDir := filepath.Join(home, "run", project)
	epPath = filepath.Join(runDir, "endpoint.json")
	lockPath = filepath.Join(runDir, "backend.lock")

	stdout = &bytes.Buffer{}
	stderr = &bytes.Buffer{}
	cmd = exec.Command(bin, "--project", project, "serve", "--addr", "127.0.0.1:0")
	cmd.Env = isolatedEnv(home)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start serve subprocess: %v", err)
	}

	waitDone := make(chan struct{})
	var waitErr error
	go func() {
		defer close(waitDone)
		waitErr = cmd.Wait()
	}()
	wait = func() error {
		<-waitDone
		return waitErr
	}

	t.Cleanup(func() {
		select {
		case <-waitDone:
			return
		default:
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			<-waitDone
		}
	})

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := rt.ReadEndpoint(epPath); err == nil {
			return cmd, stdout, stderr, epPath, lockPath, wait
		}
		select {
		case <-waitDone:
			t.Fatalf("serve subprocess exited prematurely before writing %s: %v\nstdout:\n%s\nstderr:\n%s", epPath, waitErr, stdout.String(), stderr.String())
		case <-time.After(25 * time.Millisecond):
		}
	}
	_ = cmd.Process.Kill()
	<-waitDone
	t.Fatalf("timed out waiting for %s\nstdout:\n%s\nstderr:\n%s", epPath, stdout.String(), stderr.String())
	return nil, nil, nil, "", "", nil
}

func TestChaosSIGKILLRecovery(t *testing.T) {
	bin := buildChaosBinary(t)
	home := filepath.Join(t.TempDir(), "esperanto-home")

	seedOut := mustRunOK(t, bin, home, "", "--project", "atlas", "--as", "human", "post", "seed post")
	if !strings.Contains(seedOut, "P0001") {
		t.Fatalf("seed post stdout missing P0001:\n%s", seedOut)
	}

	cmd, stdout, stderr, epPath, lockPath, wait := startServeSubprocess(t, bin, home, "atlas")
	if locked, err := filelock.IsLocked(lockPath); err != nil || !locked {
		t.Fatalf("expected backend.lock to be held while serving: locked=%v err=%v", locked, err)
	}

	// Reply routes through the running serve subprocess.
	p2Out := mustRunOK(t, bin, home, "", "--project", "atlas", "--as", "agent", "reply", "P0001", "through live serve")
	if !strings.Contains(p2Out, "P0002") {
		t.Fatalf("reply through live serve missing P0002:\n%s", p2Out)
	}

	// Hard-kill with SIGKILL, leaving stale endpoint.json behind.
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill serve subprocess: %v", err)
	}
	if err := wait(); err == nil {
		t.Fatalf("expected SIGKILL wait error, got nil (stdout=%q stderr=%q)", stdout.String(), stderr.String())
	}
	if _, err := os.Stat(epPath); err != nil {
		t.Fatalf("expected stale endpoint.json at %q after SIGKILL, stat err=%v", epPath, err)
	}

	// Doctor warns about stale endpoint.json while still reporting ok=true.
	docBefore := runDoctorJSON(t, bin, home, "atlas")
	if !docBefore.Report.OK {
		t.Fatalf("doctor before recovery report.ok = false: %+v", docBefore.Report)
	}
	rtCheck, found := findDoctorCheck(docBefore.Report, "backend_runtime")
	if !found {
		t.Fatalf("doctor before recovery missing backend_runtime check: %+v", docBefore.Report.Checks)
	}
	if rtCheck.Severity != "warn" {
		t.Fatalf("backend_runtime severity = %q, want warn (detail=%q)", rtCheck.Severity, rtCheck.Detail)
	}
	lowerDetail := strings.ToLower(rtCheck.Detail)
	if !strings.Contains(lowerDetail, "stale") || !strings.Contains(lowerDetail, "endpoint") {
		t.Fatalf("backend_runtime detail %q does not mention stale endpoint", rtCheck.Detail)
	}

	// Next write recovers cleanly and removes stale endpoint.json.
	p3Out := mustRunOK(t, bin, home, "", "--project", "atlas", "--as", "agent", "reply", "P0001", "after crash")
	if !strings.Contains(p3Out, "P0003") {
		t.Fatalf("reply after crash missing P0003:\n%s", p3Out)
	}
	assertPathNotExist(t, epPath)

	// Doctor reports healthy runtime and exact post count.
	docAfter := runDoctorJSON(t, bin, home, "atlas")
	if !docAfter.Report.OK {
		t.Fatalf("doctor after recovery report.ok = false: %+v", docAfter.Report)
	}
	if docAfter.Report.Stats.Posts != 3 {
		t.Fatalf("doctor after recovery posts = %d, want 3", docAfter.Report.Stats.Posts)
	}
	rtAfter, found := findDoctorCheck(docAfter.Report, "backend_runtime")
	if !found {
		t.Fatalf("doctor after recovery missing backend_runtime check: %+v", docAfter.Report.Checks)
	}
	if rtAfter.Severity != "ok" {
		t.Fatalf("backend_runtime after recovery severity = %q, want ok (detail=%q)", rtAfter.Severity, rtAfter.Detail)
	}
}

func TestChaosSIGTERMGracefulServeShutdown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGTERM graceful shutdown test requires POSIX signals")
	}

	bin := buildChaosBinary(t)
	home := filepath.Join(t.TempDir(), "esperanto-home")

	seedOut := mustRunOK(t, bin, home, "", "--project", "atlas", "--as", "human", "post", "seed post")
	if !strings.Contains(seedOut, "P0001") {
		t.Fatalf("seed post stdout missing P0001:\n%s", seedOut)
	}

	cmd, stdout, stderr, epPath, lockPath, wait := startServeSubprocess(t, bin, home, "atlas")
	if locked, err := filelock.IsLocked(lockPath); err != nil || !locked {
		t.Fatalf("expected backend.lock to be held while serving: locked=%v err=%v", locked, err)
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- wait()
	}()
	select {
	case err := <-waitDone:
		if err != nil {
			t.Fatalf("serve exited with error after SIGTERM: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
		}
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		<-waitDone
		t.Fatalf("serve did not exit within 15s after SIGTERM\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}

	if code := cmd.ProcessState.ExitCode(); code != 0 {
		t.Fatalf("serve exit code after SIGTERM = %d, want 0", code)
	}
	assertPathNotExist(t, epPath)

	locked, err := filelock.IsLocked(lockPath)
	if err != nil {
		t.Fatalf("IsLocked after SIGTERM: %v", err)
	}
	if locked {
		t.Fatalf("backend.lock still locked after SIGTERM graceful shutdown")
	}

	doc := runDoctorJSON(t, bin, home, "atlas")
	if !doc.Report.OK {
		t.Fatalf("doctor after SIGTERM report.ok = false: %+v", doc.Report)
	}
	if doc.Report.Stats.Posts != 1 {
		t.Fatalf("doctor after SIGTERM posts = %d, want 1", doc.Report.Stats.Posts)
	}
}

func TestChaos8OSProcessesConcurrentLocalWrites(t *testing.T) {
	bin := buildChaosBinary(t)
	home := filepath.Join(t.TempDir(), "esperanto-home")

	seedOut := mustRunOK(t, bin, home, "", "--project", "atlas", "--as", "human", "post", "seed post")
	if !strings.Contains(seedOut, "P0001") {
		t.Fatalf("seed post stdout missing P0001:\n%s", seedOut)
	}

	const (
		workers   = 8
		perWorker = 3
		wantPosts = 1 + workers*perWorker
	)

	start := make(chan struct{})
	errs := make(chan error, workers*perWorker)
	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			<-start
			actor := fmt.Sprintf("worker-%d", workerID+1)
			for i := range perWorker {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				cmd := exec.CommandContext(ctx, bin,
					"--project", "atlas",
					"--as", actor,
					"post", fmt.Sprintf("synthetic write from %s step %d", actor, i+1),
				)
				cmd.Env = isolatedEnv(home)
				var stdout, stderr bytes.Buffer
				cmd.Stdout = &stdout
				cmd.Stderr = &stderr
				err := cmd.Run()
				cancel()
				if err != nil {
					code := -1
					var exitErr *exec.ExitError
					if errors.As(err, &exitErr) {
						code = exitErr.ExitCode()
					}
					errs <- fmt.Errorf("%s step %d failed (exit=%d): %v stdout=%q stderr=%q",
						actor, i+1, code, err, stdout.String(), stderr.String())
					return
				}
				if stderr.Len() != 0 {
					errs <- fmt.Errorf("%s step %d wrote unexpected stderr: %q", actor, i+1, stderr.String())
					return
				}
				if !strings.Contains(stdout.String(), "P00") {
					errs <- fmt.Errorf("%s step %d stdout missing post ID: %q", actor, i+1, stdout.String())
					return
				}
			}
		}(w)
	}

	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Error(err)
	}
	if t.Failed() {
		t.FailNow()
	}

	doc := runDoctorJSON(t, bin, home, "atlas")
	if !doc.Report.OK {
		t.Fatalf("doctor after concurrent OS writes report.ok = false: %+v", doc.Report)
	}
	if doc.Report.Stats.Posts != wantPosts {
		t.Fatalf("doctor posts = %d, want %d", doc.Report.Stats.Posts, wantPosts)
	}
	rtCheck, found := findDoctorCheck(doc.Report, "backend_runtime")
	if !found || rtCheck.Severity != "ok" {
		t.Fatalf("unexpected backend_runtime check after concurrent writes: found=%v check=%+v", found, rtCheck)
	}
}
