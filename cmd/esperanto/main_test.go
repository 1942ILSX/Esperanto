package main_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/1942ILSX/Esperanto/internal/core"
	"github.com/1942ILSX/Esperanto/internal/filelock"
	rt "github.com/1942ILSX/Esperanto/internal/runtime"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
)

type cmdOutput struct {
	code   int
	stdout string
	stderr string
}

func buildEsperantoBinary(t *testing.T, flags ...string) string {
	t.Helper()
	name := "esperanto"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), name)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	args := append([]string{"build", "-o", binPath}, flags...)
	cmd := exec.CommandContext(ctx, "go", append(args, ".")...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build esperanto failed: %v\n%s", err, string(out))
	}
	return binPath
}

func isolatedEnv(home string, extra ...string) []string {
	base := os.Environ()
	filtered := make([]string, 0, len(base)+len(extra)+3)
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.EqualFold(key, "ESPERANTO_HOME"),
			strings.EqualFold(key, "ESPERANTO_PROJECT"),
			strings.EqualFold(key, "HTTP_PROXY"),
			strings.EqualFold(key, "HTTPS_PROXY"),
			strings.EqualFold(key, "ALL_PROXY"),
			strings.EqualFold(key, "NO_PROXY"):
			continue
		}
		filtered = append(filtered, kv)
	}
	filtered = append(filtered, "ESPERANTO_HOME="+home, "NO_PROXY=127.0.0.1,localhost")
	filtered = append(filtered, extra...)
	return filtered
}

func runBinary(t *testing.T, bin, home, stdin string, args ...string) cmdOutput {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = isolatedEnv(home)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("exec %v failed unexpectedly: %v", args, err)
		}
	}
	return cmdOutput{
		code:   code,
		stdout: stdout.String(),
		stderr: stderr.String(),
	}
}

func mustRunOK(t *testing.T, bin, home, stdin string, args ...string) string {
	t.Helper()
	out := runBinary(t, bin, home, stdin, args...)
	if out.code != 0 {
		t.Fatalf("esperanto %v exited %d, want 0\nstdout:\n%s\nstderr:\n%s", args, out.code, out.stdout, out.stderr)
	}
	if out.stderr != "" {
		t.Fatalf("esperanto %v wrote unexpected stderr:\n%s", args, out.stderr)
	}
	return out.stdout
}

func assertPathNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %q not to exist, stat err=%v", path, err)
	}
}

func TestEsperantoBinary(t *testing.T) {
	bin := buildEsperantoBinary(t)

	t.Run("help exits 0 with clean stderr and leaves ESPERANTO_HOME untouched", func(t *testing.T) {
		for _, args := range [][]string{
			{"--help"},
			{"-h"},
			nil,
			{"post", "--help"},
		} {
			home := filepath.Join(t.TempDir(), "esperanto-home")
			out := runBinary(t, bin, home, "", args...)
			if out.code != 0 {
				t.Fatalf("args %v code = %d, want 0; stderr=%q", args, out.code, out.stderr)
			}
			if out.stderr != "" {
				t.Fatalf("args %v wrote unexpected stderr: %q", args, out.stderr)
			}
			if strings.TrimSpace(out.stdout) == "" {
				t.Fatalf("args %v produced empty stdout", args)
			}
			assertPathNotExist(t, home)
		}
	})

	t.Run("full local subprocess handoff", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "esperanto-home")

		postBody := "# 两字中文检索方案\n\n支持 `对空` 与 `Fill` 检索，保留 <tag> & 原始文本。\n"
		p1Out := mustRunOK(t, bin, home, postBody,
			"--project", "atlas", "--as", "human",
			"post", "--kind", "proposal", "--track", "search",
			"--title", "修复对空检索", "-",
		)
		if !strings.Contains(p1Out, "P0001") {
			t.Fatalf("post stdout missing P0001:\n%s", p1Out)
		}

		p2Out := mustRunOK(t, bin, home, "",
			"--project", "atlas", "--as", "codex",
			"reply", "P0001", "--relation", "challenges", "--kind", "review",
			"已复现对空问题，请补充英文缩写边界。",
		)
		if !strings.Contains(p2Out, "P0002") {
			t.Fatalf("reply stdout missing P0002:\n%s", p2Out)
		}

		i1Out := mustRunOK(t, bin, home, "",
			"--project", "atlas", "--as", "human",
			"ask", "P0002", "--to", "codex", "--kind", "review",
			"请给出英文缩写与 Fill 基准测试结果",
		)
		if !strings.Contains(i1Out, "I001") || !strings.Contains(i1Out, "OPEN [unverified]") {
			t.Fatalf("ask stdout unexpected:\n%s", i1Out)
		}

		claimOut := mustRunOK(t, bin, home, "",
			"--project", "atlas", "--as", "codex",
			"claim", "I001", "--expected-version", "1",
		)
		if !strings.Contains(claimOut, "CLAIMED") || !strings.Contains(claimOut, "Claimant: codex") {
			t.Fatalf("claim stdout unexpected:\n%s", claimOut)
		}

		respOut := mustRunOK(t, bin, home, "",
			"--project", "atlas", "--as", "codex",
			"respond", "I001", "--post", "P0002", "已完成分析并附复现记录",
		)
		if !strings.Contains(respOut, "RESPONDED [unverified]") {
			t.Fatalf("respond stdout unexpected:\n%s", respOut)
		}

		verOut := mustRunOK(t, bin, home, "",
			"--project", "atlas", "--as", "human",
			"verify", "I001", "--evidence", "P0002", "--note", "核验无误报",
		)
		if !strings.Contains(verOut, "RESPONDED [VERIFIED by human via P0002]") {
			t.Fatalf("verify stdout unexpected:\n%s", verOut)
		}

		resOut := mustRunOK(t, bin, home, "",
			"--project", "atlas", "--as", "human",
			"resolve", "I001", "--disposition", "ACCEPT", "--note", "验收通过",
		)
		if !strings.Contains(resOut, "RESOLVED [VERIFIED by human via P0002] [ACCEPT]") {
			t.Fatalf("resolve stdout unexpected:\n%s", resOut)
		}

		showPostJSON := mustRunOK(t, bin, home, "", "--project", "atlas", "show", "P0001", "--json")
		if strings.Contains(showPostJSON, `\u003c`) || strings.Contains(showPostJSON, `\u0026`) {
			t.Fatalf("show P0001 --json unexpectedly HTML-escaped output:\n%s", showPostJSON)
		}
		var postRes core.Result
		if err := json.Unmarshal([]byte(showPostJSON), &postRes); err != nil {
			t.Fatalf("show P0001 --json invalid JSON: %v\n%s", err, showPostJSON)
		}
		if postRes.SchemaVersion != core.SchemaVersion || postRes.Post == nil || postRes.Post.Body != postBody {
			t.Fatalf("show P0001 --json mismatch: %+v", postRes)
		}

		showItemJSON := mustRunOK(t, bin, home, "", "--project", "atlas", "show", "I001", "--json")
		var itemRes core.Result
		if err := json.Unmarshal([]byte(showItemJSON), &itemRes); err != nil {
			t.Fatalf("show I001 --json invalid JSON: %v\n%s", err, showItemJSON)
		}
		if itemRes.SchemaVersion != core.SchemaVersion || itemRes.Item == nil {
			t.Fatalf("show I001 --json missing item: %+v", itemRes)
		}
		if itemRes.Item.Status != core.StatusResolved || !itemRes.Item.Verified || itemRes.Item.Disposition != core.DispositionAccept {
			t.Fatalf("show I001 --json state unexpected: %+v", itemRes.Item)
		}

		briefOut := mustRunOK(t, bin, home, "", "--project", "atlas", "brief")
		for _, want := range []string{"Project: atlas", "search", "P0001", "P0002"} {
			if !strings.Contains(briefOut, want) {
				t.Fatalf("brief stdout missing %q:\n%s", want, briefOut)
			}
		}
	})

	t.Run("remote lab/atlas exits 6 and creates no local atlas directory", func(t *testing.T) {
		// Clean ESPERANTO_HOME: stays completely absent.
		cleanHome := filepath.Join(t.TempDir(), "clean-home")
		out := runBinary(t, bin, cleanHome, "", "--project", "lab/atlas", "post", "x")
		if out.code != 6 {
			t.Fatalf("remote post code = %d, want 6; stdout=%q stderr=%q", out.code, out.stdout, out.stderr)
		}
		if out.stdout != "" || !strings.Contains(out.stderr, "error [unavailable]:") {
			t.Fatalf("unexpected remote post output: stdout=%q stderr=%q", out.stdout, out.stderr)
		}
		assertPathNotExist(t, cleanHome)

		// JSON error check as well.
		outJSON := runBinary(t, bin, cleanHome, "", "--project", "lab/atlas", "post", "x", "--json")
		if outJSON.code != 6 || outJSON.stdout != "" {
			t.Fatalf("remote post --json code=%d stdout=%q stderr=%q", outJSON.code, outJSON.stdout, outJSON.stderr)
		}
		var env struct {
			SchemaVersion int         `json:"schema_version"`
			Error         *core.Error `json:"error"`
		}
		if err := json.Unmarshal([]byte(outJSON.stderr), &env); err != nil {
			t.Fatalf("remote post --json invalid stderr JSON: %v\n%s", err, outJSON.stderr)
		}
		if env.SchemaVersion != core.SchemaVersion || env.Error == nil || env.Error.Code != core.ErrUnavailable {
			t.Fatalf("remote post --json error envelope unexpected: %+v", env)
		}
		assertPathNotExist(t, cleanHome)

		// Existing ESPERANTO_HOME with another project: must NOT create projects/atlas.
		existingHome := filepath.Join(t.TempDir(), "existing-home")
		mustRunOK(t, bin, existingHome, "", "--project", "other", "post", "seed")
		out2 := runBinary(t, bin, existingHome, "", "--project", "lab/atlas", "post", "x")
		if out2.code != 6 {
			t.Fatalf("remote post with existing home code = %d, want 6; stderr=%q", out2.code, out2.stderr)
		}
		assertPathNotExist(t, filepath.Join(existingHome, "projects", "atlas"))
	})

	t.Run("missing project exits 2 and creates no files", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "missing-proj-home")
		out := runBinary(t, bin, home, "", "brief")
		if out.code != 2 || out.stdout != "" || !strings.Contains(out.stderr, "error [invalid]:") {
			t.Fatalf("missing project brief: code=%d stdout=%q stderr=%q", out.code, out.stdout, out.stderr)
		}
		assertPathNotExist(t, home)
	})
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type serverStartup struct {
	SchemaVersion  int          `json:"schema_version"`
	Mode           string       `json:"mode"`
	Origin         string       `json:"origin"`
	Project        core.Project `json:"project"`
	ReusedExisting bool         `json:"reused_existing"`
	LoginCode      string       `json:"login_code,omitempty"`
	Token          string       `json:"token,omitempty"`
}

type backgroundServer struct {
	cmd      *exec.Cmd
	stderr   *syncBuffer
	waitDone chan struct{}
	waitErr  error
	startup  serverStartup
	raw      string
}

func startBackgroundServer(t *testing.T, bin, home, stdin string, args ...string) *backgroundServer {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = isolatedEnv(home)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	var stderr syncBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		t.Fatalf("start %v: %v", args, err)
	}

	waitDone := make(chan struct{})
	srv := &backgroundServer{
		cmd:      cmd,
		stderr:   &stderr,
		waitDone: waitDone,
	}
	go func() {
		defer close(waitDone)
		defer pw.Close()
		srv.waitErr = cmd.Wait()
	}()

	pipeDone := make(chan struct{})
	startupCh := make(chan struct {
		raw     string
		payload serverStartup
		err     error
	}, 1)
	go func() {
		defer close(pipeDone)
		var raw json.RawMessage
		err := json.NewDecoder(pr).Decode(&raw)
		var s serverStartup
		if err == nil {
			err = json.Unmarshal(raw, &s)
		}
		startupCh <- struct {
			raw     string
			payload serverStartup
			err     error
		}{raw: string(raw), payload: s, err: err}
		_, _ = io.Copy(io.Discard, pr)
	}()

	t.Cleanup(func() {
		select {
		case <-waitDone:
		default:
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			<-waitDone
		}
		<-pipeDone
		_ = pr.Close()
	})

	select {
	case res := <-startupCh:
		if res.err != nil {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			<-waitDone
			t.Fatalf("decode startup JSON for %v: %v (waitErr=%v stderr=%q)", args, res.err, srv.waitErr, stderr.String())
		}
		srv.startup = res.payload
		srv.raw = res.raw
	case <-waitDone:
		t.Fatalf("%v exited before writing startup JSON: %v\nstderr:\n%s", args, srv.waitErr, stderr.String())
	case <-time.After(15 * time.Second):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-waitDone
		t.Fatalf("timed out waiting for startup JSON from %v\nstderr:\n%s", args, stderr.String())
	}
	return srv
}

func stopBackgroundServer(t *testing.T, srv *backgroundServer, label string) {
	t.Helper()
	select {
	case <-srv.waitDone:
		t.Fatalf("%s exited prematurely before shutdown signal: %v\nstderr:\n%s", label, srv.waitErr, srv.stderr.String())
	default:
	}
	if runtime.GOOS == "windows" {
		if err := srv.cmd.Process.Kill(); err != nil {
			t.Fatalf("kill %s on windows: %v", label, err)
		}
		select {
		case <-srv.waitDone:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s did not exit within 5s after Kill()", label)
		}
		return
	}
	if err := srv.cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatalf("signal %s os.Interrupt: %v", label, err)
	}
	select {
	case <-srv.waitDone:
		if srv.waitErr != nil {
			t.Fatalf("%s exited with error after os.Interrupt: %v\nstderr:\n%s", label, srv.waitErr, srv.stderr.String())
		}
		if code := srv.cmd.ProcessState.ExitCode(); code != 0 {
			t.Fatalf("%s exit code = %d, want 0", label, code)
		}
	case <-time.After(15 * time.Second):
		_ = srv.cmd.Process.Kill()
		select {
		case <-srv.waitDone:
		case <-time.After(5 * time.Second):
		}
		t.Fatalf("%s did not exit within 15s after os.Interrupt\nstderr:\n%s", label, srv.stderr.String())
	}
}

func doBrowserRequest(t *testing.T, client *http.Client, method, url, body string, headers map[string]string) (int, []byte) {
	t.Helper()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		t.Fatalf("new request %s %s: %v", method, url, err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response %s %s: %v", method, url, err)
	}
	return resp.StatusCode, data
}

func assertBriefContains(t *testing.T, source string, res core.Result, postIDs, itemIDs []string) {
	t.Helper()
	seenPosts := make(map[string]bool, len(res.Posts))
	for _, p := range res.Posts {
		seenPosts[p.ID] = true
	}
	for _, id := range postIDs {
		if !seenPosts[id] {
			t.Fatalf("%s brief missing post %s: %+v", source, id, res.Posts)
		}
	}
	seenItems := make(map[string]bool, len(res.Items)+len(res.NeedsYou)+len(res.Waiting))
	for _, it := range res.Items {
		seenItems[it.ID] = true
	}
	for _, it := range res.NeedsYou {
		seenItems[it.ID] = true
	}
	for _, it := range res.Waiting {
		seenItems[it.ID] = true
	}
	for _, id := range itemIDs {
		if !seenItems[id] {
			t.Fatalf("%s brief missing item %s (needs_you=%+v waiting=%+v items=%+v)", source, id, res.NeedsYou, res.Waiting, res.Items)
		}
	}
}

func TestEsperantoBinaryRemoteServeConnectAndMaintenance(t *testing.T) {
	bin := buildEsperantoBinary(t)
	hostHome := filepath.Join(t.TempDir(), "host-home")
	clientHome := filepath.Join(t.TempDir(), "client-home")
	const syntheticToken = "synthetic-e2e-bearer-token-0123456789"

	// 1. Seed local project atlas on hostHome (P0001).
	seedOut := mustRunOK(t, bin, hostHome, "",
		"--project", "atlas", "--as", "human",
		"post", "--title", "为什么搜不到对空？", "复现对空检索问题",
	)
	if !strings.Contains(seedOut, "P0001") {
		t.Fatalf("seed post stdout missing P0001:\n%s", seedOut)
	}

	// 2. Start `serve --addr 127.0.0.1:0 --token-stdin --json` on hostHome.
	serveSrv := startBackgroundServer(t, bin, hostHome, syntheticToken+"\n",
		"--project", "atlas", "serve", "--addr", "127.0.0.1:0", "--token-stdin", "--json",
	)
	startup := serveSrv.startup

	if startup.SchemaVersion != core.SchemaVersion || startup.Mode != "serve" || startup.Project.Name != "atlas" {
		t.Fatalf("unexpected serve startup payload: %+v", startup)
	}
	if startup.Origin == "" || !strings.HasPrefix(startup.Origin, "http://127.0.0.1:") {
		t.Fatalf("unexpected serve origin: %q", startup.Origin)
	}
	if startup.Token != "" || strings.Contains(serveSrv.raw, syntheticToken) {
		t.Fatalf("serve startup echoed caller-provided token")
	}

	// 3. clientHome connects, reads brief, replies P0002, checks remote ui --no-open, and lists projects.
	connectJSON := mustRunOK(t, bin, clientHome, syntheticToken+"\n",
		"connect", "lab", startup.Origin, "--token-stdin", "--json",
	)
	if strings.Contains(connectJSON, syntheticToken) {
		t.Fatalf("connect --json leaked token:\n%s", connectJSON)
	}
	var connectRes struct {
		SchemaVersion int          `json:"schema_version"`
		Server        string       `json:"server"`
		URL           string       `json:"url"`
		Project       core.Project `json:"project"`
	}
	if err := json.Unmarshal([]byte(connectJSON), &connectRes); err != nil {
		t.Fatalf("connect --json invalid JSON: %v\n%s", err, connectJSON)
	}
	if connectRes.SchemaVersion != core.SchemaVersion || connectRes.Server != "lab" || connectRes.URL != startup.Origin || connectRes.Project.Name != "atlas" {
		t.Fatalf("unexpected connect --json payload: %+v", connectRes)
	}

	briefJSON := mustRunOK(t, bin, clientHome, "", "--project", "lab/atlas", "brief", "--json")
	var briefRes core.Result
	if err := json.Unmarshal([]byte(briefJSON), &briefRes); err != nil {
		t.Fatalf("remote brief --json invalid JSON: %v\n%s", err, briefJSON)
	}
	if briefRes.SchemaVersion != core.SchemaVersion || briefRes.Project.Name != "atlas" {
		t.Fatalf("unexpected remote brief payload: %+v", briefRes)
	}
	assertBriefContains(t, "remote", briefRes, []string{"P0001"}, nil)

	replyOut := mustRunOK(t, bin, clientHome, "",
		"--project", "lab/atlas", "reply", "P0001", "--as", "codex", "远端回复",
	)
	if !strings.Contains(replyOut, "P0002") {
		t.Fatalf("remote reply stdout missing P0002:\n%s", replyOut)
	}

	uiJSON := mustRunOK(t, bin, clientHome, "",
		"--project", "lab/atlas", "ui", "--no-open", "--json",
	)
	if strings.Contains(uiJSON, syntheticToken) {
		t.Fatalf("remote ui --json leaked token:\n%s", uiJSON)
	}
	var uiRes struct {
		SchemaVersion  int          `json:"schema_version"`
		Mode           string       `json:"mode"`
		Origin         string       `json:"origin"`
		Project        core.Project `json:"project"`
		ReusedExisting bool         `json:"reused_existing"`
	}
	if err := json.Unmarshal([]byte(uiJSON), &uiRes); err != nil {
		t.Fatalf("remote ui --json invalid JSON: %v\n%s", err, uiJSON)
	}
	if uiRes.SchemaVersion != core.SchemaVersion || uiRes.Mode != "remote" || uiRes.Origin != startup.Origin || uiRes.Project.Name != "atlas" || !uiRes.ReusedExisting {
		t.Fatalf("unexpected remote ui --json payload: %+v", uiRes)
	}
	assertPathNotExist(t, filepath.Join(clientHome, "projects"))

	projectsJSON := mustRunOK(t, bin, clientHome, "", "projects", "--json")
	if strings.Contains(projectsJSON, syntheticToken) {
		t.Fatalf("projects --json leaked raw token:\n%s", projectsJSON)
	}
	if strings.Contains(projectsJSON, `"token"`) {
		t.Fatalf("projects --json must not include token field:\n%s", projectsJSON)
	}
	var projectsRes struct {
		SchemaVersion int      `json:"schema_version"`
		Projects      []string `json:"projects"`
		Servers       []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"servers"`
	}
	if err := json.Unmarshal([]byte(projectsJSON), &projectsRes); err != nil {
		t.Fatalf("projects --json invalid JSON: %v\n%s", err, projectsJSON)
	}
	if projectsRes.SchemaVersion != core.SchemaVersion || len(projectsRes.Servers) != 1 || projectsRes.Servers[0].Name != "lab" || projectsRes.Servers[0].URL != startup.Origin {
		t.Fatalf("unexpected projects --json payload: %+v", projectsRes)
	}

	// 4. hostHome reads thread, backs up, exports markdown, and runs doctor while serve is live.
	threadJSON := mustRunOK(t, bin, hostHome, "", "--project", "atlas", "thread", "P0001", "--json")
	var threadRes core.Result
	if err := json.Unmarshal([]byte(threadJSON), &threadRes); err != nil {
		t.Fatalf("host thread --json invalid JSON: %v\n%s", err, threadJSON)
	}
	foundP2 := false
	for _, p := range threadRes.Posts {
		if p.ID == "P0002" && p.Body == "远端回复" {
			foundP2 = true
			break
		}
	}
	if !foundP2 {
		t.Fatalf("host thread P0001 missing remote reply P0002: %+v", threadRes.Posts)
	}

	maintDir := t.TempDir()
	backupPath := filepath.Join(maintDir, "atlas-backup.db")
	exportPath := filepath.Join(maintDir, "atlas-export.md")
	mustRunOK(t, bin, hostHome, "", "--project", "atlas", "backup", "--out", backupPath)
	mustRunOK(t, bin, hostHome, "", "--project", "atlas", "export", "--format", "markdown", "--out", exportPath)
	if info, err := os.Stat(backupPath); err != nil || info.Size() == 0 {
		t.Fatalf("expected non-empty backup at %q: info=%v err=%v", backupPath, info, err)
	}
	if exportData, err := os.ReadFile(exportPath); err != nil || !strings.Contains(string(exportData), "远端回复") {
		t.Fatalf("expected markdown export containing remote reply at %q: err=%v len=%d", exportPath, err, len(exportData))
	}

	doc := runDoctorJSON(t, bin, hostHome, "atlas")
	if !doc.Report.OK || doc.Report.Stats.Posts != 2 {
		t.Fatalf("host doctor unexpected report: %+v", doc.Report)
	}
	rtCheck, found := findDoctorCheck(doc.Report, "backend_runtime")
	if !found || rtCheck.Severity != "ok" {
		t.Fatalf("host doctor backend_runtime unexpected: found=%v check=%+v", found, rtCheck)
	}

	// 5. Stop serve with os.Interrupt on POSIX and Process.Kill on Windows.
	stopBackgroundServer(t, serveSrv, "serve")
	if strings.Contains(serveSrv.stderr.String(), syntheticToken) {
		t.Fatalf("serve stderr leaked caller-provided token")
	}

	// 6. Offline client write exits 6 (unavailable) and does not create clientHome/projects.
	offline := runBinary(t, bin, clientHome, "", "--project", "lab/atlas", "post", "offline write", "--json")
	if offline.code != 6 {
		t.Fatalf("offline remote post code = %d, want 6; stdout=%q stderr=%q", offline.code, offline.stdout, offline.stderr)
	}
	if offline.stdout != "" {
		t.Fatalf("offline remote post emitted stdout: %q", offline.stdout)
	}
	if strings.Contains(offline.stderr, syntheticToken) {
		t.Fatalf("offline remote post stderr leaked caller-provided token")
	}
	var errEnv struct {
		SchemaVersion int         `json:"schema_version"`
		Error         *core.Error `json:"error"`
	}
	if err := json.Unmarshal([]byte(offline.stderr), &errEnv); err != nil {
		t.Fatalf("offline remote post stderr invalid JSON: %v\n%s", err, offline.stderr)
	}
	if errEnv.SchemaVersion != core.SchemaVersion || errEnv.Error == nil || errEnv.Error.Code != core.ErrUnavailable {
		t.Fatalf("offline remote post error envelope unexpected: %+v", errEnv)
	}
	assertPathNotExist(t, filepath.Join(clientHome, "projects"))
}

func TestEsperantoBinaryUIReuseQuitAndBackupRestore(t *testing.T) {
	bin := buildEsperantoBinary(t)
	home := filepath.Join(t.TempDir(), "esperanto-home")

	// 1. Seed local atlas (P0001).
	seedOut := mustRunOK(t, bin, home, "",
		"--project", "atlas", "--as", "human",
		"post", "--title", "Initial proposal", "Seed post body for UI reuse",
	)
	if !strings.Contains(seedOut, "P0001") {
		t.Fatalf("seed post stdout missing P0001:\n%s", seedOut)
	}

	// 2. Start real `ui --no-open --addr 127.0.0.1:0 --json` subprocess.
	uiSrv := startBackgroundServer(t, bin, home, "",
		"--project", "atlas", "ui", "--no-open", "--addr", "127.0.0.1:0", "--json",
	)
	startup := uiSrv.startup
	if startup.SchemaVersion != core.SchemaVersion || startup.Mode != "ui" || startup.ReusedExisting {
		t.Fatalf("unexpected ui startup payload: %+v", startup)
	}
	if startup.Project.Name != "atlas" || startup.Project.ID == "" {
		t.Fatalf("unexpected ui startup project: %+v", startup.Project)
	}
	if !strings.HasPrefix(startup.Origin, "http://127.0.0.1:") {
		t.Fatalf("unexpected ui origin: %q", startup.Origin)
	}
	if startup.LoginCode == "" {
		t.Fatalf("ui startup missing login_code: %+v", startup)
	}

	// 3. While ui is live, CLI reply/ask/brief reuse the running UI backend.
	replyOut := mustRunOK(t, bin, home, "",
		"--project", "atlas", "--as", "codex",
		"reply", "P0001", "Reply routed through running UI",
	)
	if !strings.Contains(replyOut, "P0002") {
		t.Fatalf("reply stdout missing P0002:\n%s", replyOut)
	}

	askOut := mustRunOK(t, bin, home, "",
		"--project", "atlas", "--as", "human",
		"ask", "P0001", "--kind", "review",
		"Please verify the UI reuse path",
	)
	if !strings.Contains(askOut, "I001") {
		t.Fatalf("ask stdout missing I001:\n%s", askOut)
	}

	cliBriefJSON := mustRunOK(t, bin, home, "", "--project", "atlas", "brief", "--json")
	var cliBrief core.Result
	if err := json.Unmarshal([]byte(cliBriefJSON), &cliBrief); err != nil {
		t.Fatalf("cli brief --json invalid JSON: %v\n%s", err, cliBriefJSON)
	}
	if cliBrief.SchemaVersion != core.SchemaVersion || cliBrief.Project.ID != startup.Project.ID {
		t.Fatalf("unexpected cli brief payload: %+v", cliBrief)
	}
	assertBriefContains(t, "cli", cliBrief, []string{"P0001", "P0002"}, []string{"I001"})

	// 4. Act as browser HTTP client against origin: session -> execute -> quit.
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	loginBody, err := json.Marshal(map[string]string{"token": startup.LoginCode})
	if err != nil {
		t.Fatalf("marshal login body: %v", err)
	}
	statusCode, respBody := doBrowserRequest(t, client, http.MethodPost, startup.Origin+"/api/v1/session", string(loginBody), map[string]string{
		"Origin":              startup.Origin,
		"X-Esperanto-Version": "1",
		"Content-Type":        "application/json",
	})
	if statusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/session status = %d, want 200; body=%s", statusCode, string(respBody))
	}
	var sessionRes struct {
		SessionToken string       `json:"session_token"`
		Project      core.Project `json:"project"`
	}
	if err := json.Unmarshal(respBody, &sessionRes); err != nil {
		t.Fatalf("decode session response: %v\n%s", err, string(respBody))
	}
	if sessionRes.SessionToken == "" || sessionRes.Project.ID != startup.Project.ID {
		t.Fatalf("unexpected session response: %+v", sessionRes)
	}

	statusCode, respBody = doBrowserRequest(t, client, http.MethodPost, startup.Origin+"/api/v1/execute", `{"op":"brief"}`, map[string]string{
		"Origin":              startup.Origin,
		"X-Esperanto-Version": "1",
		"X-Session-Token":     sessionRes.SessionToken,
		"X-Project-ID":        startup.Project.ID,
		"Content-Type":        "application/json",
	})
	if statusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/execute status = %d, want 200; body=%s", statusCode, string(respBody))
	}
	var browserBrief core.Result
	if err := json.Unmarshal(respBody, &browserBrief); err != nil {
		t.Fatalf("decode browser brief response: %v\n%s", err, string(respBody))
	}
	if browserBrief.SchemaVersion != core.SchemaVersion || browserBrief.Project.ID != startup.Project.ID {
		t.Fatalf("unexpected browser brief response: %+v", browserBrief)
	}
	assertBriefContains(t, "browser", browserBrief, []string{"P0001", "P0002"}, []string{"I001"})

	statusCode, respBody = doBrowserRequest(t, client, http.MethodPost, startup.Origin+"/api/v1/quit", "", map[string]string{
		"Origin":              startup.Origin,
		"X-Esperanto-Version": "1",
		"X-Session-Token":     sessionRes.SessionToken,
	})
	if statusCode != http.StatusNoContent {
		t.Fatalf("POST /api/v1/quit status = %d, want 204; body=%s", statusCode, string(respBody))
	}

	select {
	case <-uiSrv.waitDone:
		if uiSrv.waitErr != nil {
			t.Fatalf("ui exited with error after /api/v1/quit: %v\nstderr:\n%s", uiSrv.waitErr, uiSrv.stderr.String())
		}
		if code := uiSrv.cmd.ProcessState.ExitCode(); code != 0 {
			t.Fatalf("ui exit code = %d, want 0", code)
		}
	case <-time.After(10 * time.Second):
		_ = uiSrv.cmd.Process.Kill()
		<-uiSrv.waitDone
		t.Fatalf("ui did not exit within 10s after /api/v1/quit\nstderr:\n%s", uiSrv.stderr.String())
	}

	// 5. After ui exits, CLI falls back cleanly to direct local access.
	p3Out := mustRunOK(t, bin, home, "",
		"--project", "atlas", "--as", "human",
		"post", "Direct write after UI quit",
	)
	if !strings.Contains(p3Out, "P0003") {
		t.Fatalf("post stdout missing P0003:\n%s", p3Out)
	}

	doc := runDoctorJSON(t, bin, home, "atlas")
	if !doc.Report.OK || doc.Report.Stats.Posts != 3 || doc.Report.Stats.Items != 1 {
		t.Fatalf("atlas doctor unexpected report: %+v", doc.Report)
	}

	// 6. Backup atlas and restore into atlas-restored, verifying counts and generation rotation.
	snapPath := filepath.Join(t.TempDir(), "snap.db")
	backupJSON := mustRunOK(t, bin, home, "", "--project", "atlas", "backup", "--out", snapPath, "--json")
	var backupEnv struct {
		SchemaVersion int          `json:"schema_version"`
		Op            string       `json:"op"`
		Project       core.Project `json:"project"`
		Path          string       `json:"path"`
	}
	if err := json.Unmarshal([]byte(backupJSON), &backupEnv); err != nil {
		t.Fatalf("backup --json invalid JSON: %v\n%s", err, backupJSON)
	}
	if backupEnv.SchemaVersion != core.SchemaVersion || backupEnv.Op != "backup" || backupEnv.Project.ID != startup.Project.ID {
		t.Fatalf("unexpected backup --json payload: %+v", backupEnv)
	}

	restoreJSON := mustRunOK(t, bin, home, "", "restore", "--from", snapPath, "--project", "atlas-restored", "--json")
	var restoreEnv struct {
		SchemaVersion int                  `json:"schema_version"`
		Op            string               `json:"op"`
		Report        sqlite.RestoreReport `json:"report"`
	}
	if err := json.Unmarshal([]byte(restoreJSON), &restoreEnv); err != nil {
		t.Fatalf("restore --json invalid JSON: %v\n%s", err, restoreJSON)
	}
	if restoreEnv.SchemaVersion != core.SchemaVersion || restoreEnv.Op != "restore" {
		t.Fatalf("unexpected restore --json envelope: %+v", restoreEnv)
	}
	rep := restoreEnv.Report
	if rep.Project.Name != "atlas-restored" || rep.Stats.Posts != 3 || rep.Stats.Items != 1 {
		t.Fatalf("unexpected restore report: %+v", rep)
	}
	if rep.OldGeneration == "" || rep.NewGeneration == "" || rep.OldGeneration == rep.NewGeneration {
		t.Fatalf("expected rotated generation on restore, got old=%q new=%q", rep.OldGeneration, rep.NewGeneration)
	}
	if rep.OldGeneration != doc.Report.Generation {
		t.Fatalf("restore OldGeneration = %q, want pre-backup atlas generation %q", rep.OldGeneration, doc.Report.Generation)
	}
	if strings.Contains(uiSrv.stderr.String(), startup.LoginCode) {
		t.Fatalf("ui stderr leaked login_code")
	}

	restoredDoc := runDoctorJSON(t, bin, home, "atlas-restored")
	if !restoredDoc.Report.OK || restoredDoc.Report.Stats.Posts != 3 || restoredDoc.Report.Stats.Items != 1 {
		t.Fatalf("atlas-restored doctor unexpected report: %+v", restoredDoc.Report)
	}
	if restoredDoc.Report.Generation != rep.NewGeneration || restoredDoc.Report.Generation == rep.OldGeneration {
		t.Fatalf("atlas-restored doctor generation = %q, want %q (old %q)", restoredDoc.Report.Generation, rep.NewGeneration, rep.OldGeneration)
	}
}

func TestEsperantoBinaryUIAttachesToRunningServe(t *testing.T) {
	bin := buildEsperantoBinary(t)
	home := filepath.Join(t.TempDir(), "esperanto-home")
	const syntheticToken = "synthetic-ui-attach-bearer-token-012345"

	seedOut := mustRunOK(t, bin, home, "",
		"--project", "atlas", "--as", "human",
		"post", "--title", "Seed post", "Serve backend seed",
	)
	if !strings.Contains(seedOut, "P0001") {
		t.Fatalf("seed post stdout missing P0001:\n%s", seedOut)
	}

	serveSrv := startBackgroundServer(t, bin, home, syntheticToken+"\n",
		"--project", "atlas", "serve", "--addr", "127.0.0.1:0", "--token-stdin", "--json",
	)
	if serveSrv.startup.SchemaVersion != core.SchemaVersion || serveSrv.startup.Mode != "serve" || serveSrv.startup.Project.Name != "atlas" {
		t.Fatalf("unexpected serve startup payload: %+v", serveSrv.startup)
	}
	if !strings.HasPrefix(serveSrv.startup.Origin, "http://127.0.0.1:") {
		t.Fatalf("unexpected serve origin: %q", serveSrv.startup.Origin)
	}
	if serveSrv.startup.Token != "" || strings.Contains(serveSrv.raw, syntheticToken) {
		t.Fatalf("serve startup echoed caller-provided token")
	}

	start := time.Now()
	uiJSON := mustRunOK(t, bin, home, "", "--project", "atlas", "ui", "--no-open", "--json")
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("ui attach took %v, expected prompt return", elapsed)
	}
	if strings.Contains(uiJSON, syntheticToken) {
		t.Fatalf("ui attach JSON leaked bearer token:\n%s", uiJSON)
	}

	var uiRes serverStartup
	if err := json.Unmarshal([]byte(uiJSON), &uiRes); err != nil {
		t.Fatalf("ui --json invalid JSON: %v\n%s", err, uiJSON)
	}
	if uiRes.SchemaVersion != core.SchemaVersion || !uiRes.ReusedExisting || uiRes.Mode != "serve" {
		t.Fatalf("unexpected ui attach payload: %+v", uiRes)
	}
	if uiRes.Origin != serveSrv.startup.Origin || uiRes.LoginCode != "" {
		t.Fatalf("ui attach origin/login_code mismatch: got origin=%q login_code=%q, want origin=%q login_code=\"\"", uiRes.Origin, uiRes.LoginCode, serveSrv.startup.Origin)
	}
	if uiRes.Project != serveSrv.startup.Project {
		t.Fatalf("ui attach project = %+v, want %+v", uiRes.Project, serveSrv.startup.Project)
	}

	select {
	case <-serveSrv.waitDone:
		t.Fatalf("serve exited unexpectedly after ui attach: %v\nstderr:\n%s", serveSrv.waitErr, serveSrv.stderr.String())
	default:
	}

	p2Out := mustRunOK(t, bin, home, "",
		"--project", "atlas", "--as", "codex",
		"post", "Write while serve remains running",
	)
	if !strings.Contains(p2Out, "P0002") {
		t.Fatalf("post stdout missing P0002:\n%s", p2Out)
	}

	stopBackgroundServer(t, serveSrv, "serve")
	if strings.Contains(serveSrv.stderr.String(), syntheticToken) {
		t.Fatalf("serve stderr leaked caller-provided token")
	}
}

func TestEsperantoBinaryServePrincipalAndGeneratedToken(t *testing.T) {
	bin := buildEsperantoBinary(t)
	hostHome := filepath.Join(t.TempDir(), "host-home")
	clientHome := filepath.Join(t.TempDir(), "client-home")

	// Seed local project corp on hostHome (serve requires an existing project).
	seedOut := mustRunOK(t, bin, hostHome, "",
		"--project", "corp", "--as", "owner",
		"post", "--title", "Seed corp", "Initial local post",
	)
	if !strings.Contains(seedOut, "P0001") {
		t.Fatalf("seed post stdout missing P0001:\n%s", seedOut)
	}

	// Start serve with --principal and no caller-provided token so it auto-generates one.
	serveSrv := startBackgroundServer(t, bin, hostHome, "",
		"--project", "corp", "serve", "--addr", "127.0.0.1:0", "--principal", "alice-bot", "--json",
	)
	startup := serveSrv.startup
	if startup.SchemaVersion != core.SchemaVersion || startup.Mode != "serve" || startup.Project.Name != "corp" {
		t.Fatalf("unexpected serve startup payload: %+v", startup)
	}
	if startup.Origin == "" || !strings.HasPrefix(startup.Origin, "http://127.0.0.1:") {
		t.Fatalf("unexpected serve origin: %q", startup.Origin)
	}
	token := startup.Token
	if strings.TrimSpace(token) == "" || len(token) < 16 {
		t.Fatalf("expected non-empty generated token in startup JSON, got %q", token)
	}

	// Connect client using the auto-generated bearer token via stdin.
	connectOut := runBinary(t, bin, clientHome, token+"\n",
		"connect", "srv", startup.Origin, "--token-stdin",
	)
	if connectOut.code != 0 || connectOut.stderr != "" {
		t.Fatalf("connect srv failed: code=%d stdout=%q stderr=%q", connectOut.code, connectOut.stdout, connectOut.stderr)
	}
	if strings.Contains(connectOut.stdout, token) || strings.Contains(connectOut.stderr, token) {
		t.Fatalf("connect output leaked generated token")
	}

	// Post without --as: server must attribute authorship to the configured principal.
	postOut := runBinary(t, bin, clientHome, "",
		"--project", "srv/corp", "post", "Hello from principal", "--json",
	)
	if postOut.code != 0 {
		t.Fatalf("remote post failed: code=%d stdout=%q stderr=%q", postOut.code, postOut.stdout, postOut.stderr)
	}
	if strings.Contains(postOut.stdout, token) || strings.Contains(postOut.stderr, token) {
		t.Fatalf("post output leaked generated token")
	}
	var postRes core.Result
	if err := json.Unmarshal([]byte(postOut.stdout), &postRes); err != nil {
		t.Fatalf("post --json invalid JSON: %v\n%s", err, postOut.stdout)
	}
	if postRes.SchemaVersion != core.SchemaVersion || postRes.Post == nil {
		t.Fatalf("post --json missing post: %+v", postRes)
	}
	if postRes.Post.Author != "alice-bot" {
		t.Fatalf("post author = %q, want %q", postRes.Post.Author, "alice-bot")
	}
	if postRes.Post.Body != "Hello from principal" {
		t.Fatalf("post body = %q, want %q", postRes.Post.Body, "Hello from principal")
	}

	// Catchup without --as or --consumer must succeed using the principal identity and include the post event.
	catchupOut := runBinary(t, bin, clientHome, "",
		"--project", "srv/corp", "catchup", "--json",
	)
	if catchupOut.code != 0 {
		t.Fatalf("remote catchup failed: code=%d stdout=%q stderr=%q", catchupOut.code, catchupOut.stdout, catchupOut.stderr)
	}
	if strings.Contains(catchupOut.stdout, token) || strings.Contains(catchupOut.stderr, token) {
		t.Fatalf("catchup output leaked generated token")
	}
	var catchupRes core.Result
	if err := json.Unmarshal([]byte(catchupOut.stdout), &catchupRes); err != nil {
		t.Fatalf("catchup --json invalid JSON: %v\n%s", err, catchupOut.stdout)
	}
	if catchupRes.SchemaVersion != core.SchemaVersion {
		t.Fatalf("catchup schema_version = %d, want %d", catchupRes.SchemaVersion, core.SchemaVersion)
	}
	foundPostEvent := false
	for _, ev := range catchupRes.Events {
		if ev.Op == core.OpPost && ev.Target == postRes.Post.ID && ev.Actor == "alice-bot" {
			foundPostEvent = true
			break
		}
	}
	if !foundPostEvent {
		t.Fatalf("catchup events missing post %s by alice-bot: %+v", postRes.Post.ID, catchupRes.Events)
	}
	assertPathNotExist(t, filepath.Join(clientHome, "projects"))

	// Doctor on hostHome must succeed and never expose the generated token.
	docOut := runBinary(t, bin, hostHome, "", "--project", "corp", "doctor", "--json")
	if docOut.code != 0 {
		t.Fatalf("doctor failed: code=%d stdout=%q stderr=%q", docOut.code, docOut.stdout, docOut.stderr)
	}
	if strings.Contains(docOut.stdout, token) || strings.Contains(docOut.stderr, token) {
		t.Fatalf("doctor output leaked generated token")
	}
	var docEnv doctorEnvelope
	if err := json.Unmarshal([]byte(docOut.stdout), &docEnv); err != nil {
		t.Fatalf("doctor --json invalid JSON: %v\n%s", err, docOut.stdout)
	}
	if !docEnv.Report.OK || docEnv.Report.Stats.Posts != 2 {
		t.Fatalf("unexpected doctor report: %+v", docEnv.Report)
	}

	stopBackgroundServer(t, serveSrv, "serve")
	if strings.Contains(serveSrv.stderr.String(), token) {
		t.Fatalf("serve stderr leaked generated token")
	}
}

func TestEsperantoBinaryStdinBoundaryAndErrorExitCodes(t *testing.T) {
	bin := buildEsperantoBinary(t)

	t.Run("post reads multi-line UTF-8 CJK markdown from stdin verbatim", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "utf8-stdin-home")
		body := "# 多行 Markdown 测试\n\n第一行：日本語・한국어・中文混合。\n\n- 项目 A：<tag> & \"quotes\"\n- 项目 B：`代码片段`\n\n末尾换行保留。\n"
		out := runBinary(t, bin, home, body, "--project", "notes", "--as", "tester", "post", "-", "--json")
		if out.code != 0 {
			t.Fatalf("post - --json code = %d, want 0\nstdout:\n%s\nstderr:\n%s", out.code, out.stdout, out.stderr)
		}
		if out.stderr != "" {
			t.Fatalf("post - --json wrote unexpected stderr:\n%s", out.stderr)
		}
		var res core.Result
		if err := json.Unmarshal([]byte(out.stdout), &res); err != nil {
			t.Fatalf("post - --json invalid JSON: %v\n%s", err, out.stdout)
		}
		if res.SchemaVersion != core.SchemaVersion || res.Post == nil {
			t.Fatalf("post - --json missing post: %+v", res)
		}
		if res.Post.Body != body {
			t.Fatalf("post body mismatch:\ngot:  %q\nwant: %q", res.Post.Body, body)
		}
	})

	t.Run("post rejects oversized stdin with exit 2 and leaves no project on disk", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "oversized-stdin-home")
		oversized := strings.Repeat("a", 256*1024+1)
		out := runBinary(t, bin, home, oversized, "--project", "brandnew", "post", "-")
		if out.code != 2 {
			t.Fatalf("oversized post stdin code = %d, want 2; stdout=%q stderr=%q", out.code, out.stdout, out.stderr)
		}
		if out.stdout != "" {
			t.Fatalf("oversized post stdin emitted unexpected stdout: %q", out.stdout)
		}
		if !strings.Contains(out.stderr, "error [too_large]:") {
			t.Fatalf("oversized post stdin stderr = %q, want too_large error", out.stderr)
		}
		assertPathNotExist(t, filepath.Join(home, "projects", "brandnew"))
		assertPathNotExist(t, home)
	})

	t.Run("brief on nonexistent local project exits 3 without creating DB", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "nonexistent-brief-home")
		out := runBinary(t, bin, home, "", "--project", "ghost", "brief")
		if out.code != 3 {
			t.Fatalf("brief nonexistent project code = %d, want 3; stdout=%q stderr=%q", out.code, out.stdout, out.stderr)
		}
		if out.stdout != "" {
			t.Fatalf("brief nonexistent project emitted unexpected stdout: %q", out.stdout)
		}
		if !strings.Contains(out.stderr, "error [not_found]:") {
			t.Fatalf("brief nonexistent project stderr = %q, want not_found error", out.stderr)
		}
		assertPathNotExist(t, filepath.Join(home, "projects", "ghost"))
		assertPathNotExist(t, home)
	})

	t.Run("path traversal project name exits 2", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "traversal-home")
		out := runBinary(t, bin, home, "", "--project", "../escape", "brief")
		if out.code != 2 {
			t.Fatalf("path traversal project code = %d, want 2; stdout=%q stderr=%q", out.code, out.stdout, out.stderr)
		}
		if out.stdout != "" {
			t.Fatalf("path traversal project emitted unexpected stdout: %q", out.stdout)
		}
		if !strings.Contains(out.stderr, "error [invalid]:") {
			t.Fatalf("path traversal project stderr = %q, want invalid error", out.stderr)
		}
		assertPathNotExist(t, home)
		assertPathNotExist(t, filepath.Join(filepath.Dir(home), "escape"))
		assertPathNotExist(t, filepath.Join(filepath.Dir(home), "projects", "escape"))
	})

	t.Run("unknown subcommand exits 2", func(t *testing.T) {
		home := filepath.Join(t.TempDir(), "unknown-cmd-home")
		out := runBinary(t, bin, home, "", "no-such-command")
		if out.code != 2 {
			t.Fatalf("unknown subcommand code = %d, want 2; stdout=%q stderr=%q", out.code, out.stdout, out.stderr)
		}
		if out.stdout != "" {
			t.Fatalf("unknown subcommand emitted unexpected stdout: %q", out.stdout)
		}
		if !strings.Contains(out.stderr, "error [invalid]:") {
			t.Fatalf("unknown subcommand stderr = %q, want invalid error", out.stderr)
		}
		assertPathNotExist(t, home)
	})
}

func TestEsperantoBinaryConcurrentColdProjectCreation(t *testing.T) {
	const workers = 8
	bin := buildEsperantoBinary(t)
	home := filepath.Join(t.TempDir(), "coldstart-home")

	type workerResult struct {
		out cmdOutput
		res core.Result
		err error
	}
	results := make([]workerResult, workers)
	start := make(chan struct{})

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			<-start

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			cmd := exec.CommandContext(ctx, bin,
				"--project", "coldstart",
				"post", fmt.Sprintf("parallel post %d", idx),
				"--as", fmt.Sprintf("agent%d", idx),
				"--json",
			)
			cmd.Env = isolatedEnv(home)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr

			runErr := cmd.Run()
			code := 0
			if runErr != nil {
				var exitErr *exec.ExitError
				if errors.As(runErr, &exitErr) {
					code = exitErr.ExitCode()
				} else {
					results[idx].err = fmt.Errorf("exec post: %w", runErr)
					return
				}
			}
			results[idx].out = cmdOutput{
				code:   code,
				stdout: stdout.String(),
				stderr: stderr.String(),
			}
			if code != 0 {
				return
			}
			if err := json.Unmarshal(stdout.Bytes(), &results[idx].res); err != nil {
				results[idx].err = fmt.Errorf("decode post JSON: %w", err)
			}
		}(i)
	}

	close(start)
	wg.Wait()

	var wantProj core.Project
	seenPostIDs := make(map[string]bool, workers)
	for i, r := range results {
		if r.out.code != 0 {
			t.Errorf("worker %d exited %d, want 0\nstdout:\n%s\nstderr:\n%s", i, r.out.code, r.out.stdout, r.out.stderr)
			continue
		}
		if r.out.stderr != "" {
			t.Errorf("worker %d wrote unexpected stderr:\n%s", i, r.out.stderr)
		}
		if r.err != nil {
			t.Errorf("worker %d failed: %v\nstdout:\n%s", i, r.err, r.out.stdout)
			continue
		}
		if r.res.SchemaVersion != core.SchemaVersion || r.res.Post == nil {
			t.Errorf("worker %d returned unexpected result: %+v", i, r.res)
			continue
		}
		if r.res.Project.ID == "" {
			t.Errorf("worker %d returned empty Project.ID", i)
			continue
		}
		if r.res.Project.Name != "coldstart" {
			t.Errorf("worker %d Project.Name = %q, want %q", i, r.res.Project.Name, "coldstart")
		}
		if wantProj.ID == "" {
			wantProj = r.res.Project
		} else if r.res.Project != wantProj {
			t.Errorf("worker %d Project = %+v, want %+v", i, r.res.Project, wantProj)
		}
		if seenPostIDs[r.res.Post.ID] {
			t.Errorf("worker %d produced duplicate post ID %q", i, r.res.Post.ID)
		}
		seenPostIDs[r.res.Post.ID] = true
	}

	if len(seenPostIDs) != workers {
		t.Errorf("got %d unique post IDs (%v), want %d", len(seenPostIDs), seenPostIDs, workers)
	}
	for i := 1; i <= workers; i++ {
		wantID := fmt.Sprintf("P%04d", i)
		if !seenPostIDs[wantID] {
			t.Errorf("missing expected post ID %s (got %v)", wantID, seenPostIDs)
		}
	}

	doc := runDoctorJSON(t, bin, home, "coldstart")
	if !doc.Report.OK || doc.Report.Stats.Posts != workers {
		t.Fatalf("coldstart doctor unexpected report: %+v", doc.Report)
	}
}

func TestEsperantoBinaryColdCreateRaceValidVsInvalidPreservesData(t *testing.T) {
	const (
		validWorkers    = 4
		badKindWorkers  = 2
		badCiteWorkers  = 2
		totalWorkers    = validWorkers + badKindWorkers + badCiteWorkers
		raceProjectName = "race_mix"
	)
	bin := buildEsperantoBinary(t)
	home := filepath.Join(t.TempDir(), "racemix-home")

	type workerSpec struct {
		kind     string
		wantCode int
		wantErr  string
		args     []string
	}
	specs := make([]workerSpec, 0, totalWorkers)
	for i := range validWorkers {
		specs = append(specs, workerSpec{
			kind:     "valid",
			wantCode: 0,
			args: []string{
				"--project", raceProjectName,
				"post", fmt.Sprintf("valid %d", i),
				"--as", fmt.Sprintf("ok%d", i),
				"--json",
			},
		})
	}
	for i := range badKindWorkers {
		specs = append(specs, workerSpec{
			kind:     "badkind",
			wantCode: 2,
			wantErr:  core.ErrInvalid,
			args: []string{
				"--project", raceProjectName,
				"post", fmt.Sprintf("badkind %d", i),
				"--kind", "bogus",
				"--as", fmt.Sprintf("bad%d", i),
				"--json",
			},
		})
	}
	for i := range badCiteWorkers {
		specs = append(specs, workerSpec{
			kind:     "badcite",
			wantCode: 3,
			wantErr:  core.ErrNotFound,
			args: []string{
				"--project", raceProjectName,
				"post", fmt.Sprintf("badcite %d", i),
				"--cites", "P9999",
				"--as", fmt.Sprintf("cite%d", i),
				"--json",
			},
		})
	}

	type workerResult struct {
		out cmdOutput
		res core.Result
		err error
	}
	results := make([]workerResult, len(specs))
	start := make(chan struct{})

	var wg sync.WaitGroup
	wg.Add(len(specs))
	for i, spec := range specs {
		go func(idx int, sp workerSpec) {
			defer wg.Done()
			<-start

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			cmd := exec.CommandContext(ctx, bin, sp.args...)
			cmd.Env = isolatedEnv(home)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr

			runErr := cmd.Run()
			code := 0
			if runErr != nil {
				var exitErr *exec.ExitError
				if errors.As(runErr, &exitErr) {
					code = exitErr.ExitCode()
				} else {
					results[idx].err = fmt.Errorf("exec %v: %w", sp.args, runErr)
					return
				}
			}
			results[idx].out = cmdOutput{
				code:   code,
				stdout: stdout.String(),
				stderr: stderr.String(),
			}
			if sp.wantCode == 0 && code == 0 {
				if err := json.Unmarshal(stdout.Bytes(), &results[idx].res); err != nil {
					results[idx].err = fmt.Errorf("decode post JSON: %w", err)
				}
			}
		}(i, spec)
	}

	close(start)
	wg.Wait()

	var wantProj core.Project
	seenPostIDs := make(map[string]bool, validWorkers)
	for i, sp := range specs {
		r := results[i]
		if r.err != nil {
			t.Errorf("%s worker %d failed: %v", sp.kind, i, r.err)
			continue
		}
		if r.out.code != sp.wantCode {
			t.Errorf("%s worker %d exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s",
				sp.kind, i, r.out.code, sp.wantCode, r.out.stdout, r.out.stderr)
			continue
		}
		if sp.wantCode == 0 {
			if r.out.stderr != "" {
				t.Errorf("%s worker %d wrote unexpected stderr:\n%s", sp.kind, i, r.out.stderr)
			}
			if r.res.SchemaVersion != core.SchemaVersion || r.res.Post == nil {
				t.Errorf("%s worker %d returned unexpected result: %+v", sp.kind, i, r.res)
				continue
			}
			if r.res.Project.ID == "" || r.res.Project.Name != raceProjectName {
				t.Errorf("%s worker %d unexpected project: %+v", sp.kind, i, r.res.Project)
				continue
			}
			if wantProj.ID == "" {
				wantProj = r.res.Project
			} else if r.res.Project != wantProj {
				t.Errorf("%s worker %d project = %+v, want %+v", sp.kind, i, r.res.Project, wantProj)
			}
			if seenPostIDs[r.res.Post.ID] {
				t.Errorf("%s worker %d produced duplicate post ID %q", sp.kind, i, r.res.Post.ID)
			}
			seenPostIDs[r.res.Post.ID] = true
			continue
		}

		if r.out.stdout != "" {
			t.Errorf("%s worker %d wrote unexpected stdout:\n%s", sp.kind, i, r.out.stdout)
		}
		var env struct {
			SchemaVersion int         `json:"schema_version"`
			Error         *core.Error `json:"error"`
		}
		if err := json.Unmarshal([]byte(r.out.stderr), &env); err != nil {
			t.Errorf("%s worker %d invalid JSON stderr: %v\n%s", sp.kind, i, err, r.out.stderr)
			continue
		}
		if env.SchemaVersion != core.SchemaVersion || env.Error == nil || env.Error.Code != sp.wantErr {
			t.Errorf("%s worker %d error envelope = %+v, want code %q", sp.kind, i, env, sp.wantErr)
		}
	}

	if len(seenPostIDs) != validWorkers {
		t.Errorf("got %d unique valid post IDs (%v), want %d", len(seenPostIDs), seenPostIDs, validWorkers)
	}

	doc := runDoctorJSON(t, bin, home, raceProjectName)
	if !doc.Report.OK || doc.Report.Stats.Posts != validWorkers {
		t.Fatalf("race_mix doctor unexpected report: %+v (want OK=true Posts=%d)", doc.Report, validWorkers)
	}
}

func testSQLiteDSN(absPath string, query url.Values) string {
	slashPath := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	u := url.URL{
		Scheme:   "file",
		Path:     slashPath,
		RawQuery: query.Encode(),
	}
	return u.String()
}

func copyFileRaw(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read %q: %v", src, err)
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		t.Fatalf("write %q: %v", dst, err)
	}
}

func TestEsperantoBinaryRestoreWALSidecarAndExportRedaction(t *testing.T) {
	bin := buildEsperantoBinary(t)
	home := filepath.Join(t.TempDir(), "esperanto-home")

	// Seed srcproj via the real binary.
	mustRunOK(t, bin, home, "", "--project", "srcproj", "--as", "human", "post", "--title", "Seed", "First post body")
	mustRunOK(t, bin, home, "", "--project", "srcproj", "--as", "codex", "reply", "P0001", "Reply body")
	mustRunOK(t, bin, home, "", "--project", "srcproj", "--as", "human", "ask", "P0001", "--kind", "review", "Review item body")

	srcDBPath := filepath.Join(home, "projects", "srcproj", "board.db")
	backupDir := t.TempDir()
	backupDBPath := filepath.Join(backupDir, "backup.db")
	backupWALPath := backupDBPath + "-wal"

	// Open srcproj directly, disable WAL autocheckpoint, insert a WAL-only post,
	// and copy board.db + board.db-wal while keeping the writer connection open.
	rawDB, err := sql.Open("sqlite", testSQLiteDSN(srcDBPath, url.Values{"_pragma": {"busy_timeout(5000)"}}))
	if err != nil {
		t.Fatalf("sql.Open srcproj: %v", err)
	}
	rawDB.SetMaxOpenConns(1)
	rawClosed := false
	defer func() {
		if !rawClosed {
			_ = rawDB.Close()
		}
	}()

	if _, err := rawDB.Exec(`PRAGMA wal_autocheckpoint = 0`); err != nil {
		t.Fatalf("disable wal_autocheckpoint: %v", err)
	}
	tx, err := rawDB.Begin()
	if err != nil {
		t.Fatalf("begin WAL insert tx: %v", err)
	}
	if _, err := tx.Exec(
		`INSERT INTO posts (id, author, created_at, title, summary, kind, track, body, parent_id, relation, supersedes, superseded_by, root_id, current_id, refs_json, version)
		 VALUES ('P0003', 'human', '2026-12-24T00:00:00Z', 'WAL-only post', 'WAL summary', 'note', 'default', 'Lives only in WAL sidecar', '', '', '', '', 'P0003', 'P0003', '[]', 1)`,
	); err != nil {
		_ = tx.Rollback()
		t.Fatalf("insert WAL-only post: %v", err)
	}
	if _, err := tx.Exec(
		`INSERT INTO posts_fts (post_id, title, summary, body, refs)
		 VALUES ('P0003', 'WAL-only post', 'WAL summary', 'Lives only in WAL sidecar', '')`,
	); err != nil {
		_ = tx.Rollback()
		t.Fatalf("insert WAL-only posts_fts: %v", err)
	}
	if _, err := tx.Exec(`UPDATE project_meta SET next_post_seq = 4 WHERE id = 1`); err != nil {
		_ = tx.Rollback()
		t.Fatalf("bump next_post_seq: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit WAL insert tx: %v", err)
	}

	copyFileRaw(t, srcDBPath, backupDBPath)
	copyFileRaw(t, srcDBPath+"-wal", backupWALPath)

	rawClosed = true
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close srcproj rawDB: %v", err)
	}

	walInfo, err := os.Stat(backupWALPath)
	if err != nil || walInfo.Size() == 0 {
		t.Fatalf("expected non-empty backup WAL sidecar at %q: info=%v err=%v", backupWALPath, walInfo, err)
	}

	// Verify P0003 lives strictly in the WAL sidecar and is absent from backup.db alone.
	alonePath := filepath.Join(t.TempDir(), "backup.db")
	copyFileRaw(t, backupDBPath, alonePath)
	aloneDB, err := sql.Open("sqlite", testSQLiteDSN(alonePath, url.Values{"mode": {"ro"}, "immutable": {"1"}}))
	if err != nil {
		t.Fatalf("sql.Open backup.db alone: %v", err)
	}
	var walOnlyCount, totalPosts int
	if err := aloneDB.QueryRow(`SELECT count(*) FROM posts WHERE id = 'P0003'`).Scan(&walOnlyCount); err != nil {
		_ = aloneDB.Close()
		t.Fatalf("query P0003 in backup.db alone: %v", err)
	}
	if err := aloneDB.QueryRow(`SELECT count(*) FROM posts`).Scan(&totalPosts); err != nil {
		_ = aloneDB.Close()
		t.Fatalf("query total posts in backup.db alone: %v", err)
	}
	if err := aloneDB.Close(); err != nil {
		t.Fatalf("close backup.db alone: %v", err)
	}
	if walOnlyCount != 0 || totalPosts != 2 {
		t.Fatalf("backup.db alone counts: P0003=%d total=%d, want P0003=0 total=2", walOnlyCount, totalPosts)
	}

	// Restore backup with WAL sidecar into restored_wal.
	restoreJSON := mustRunOK(t, bin, home, "", "--project", "restored_wal", "restore", "--from", backupDBPath, "--json")
	var restoreEnv struct {
		SchemaVersion int                  `json:"schema_version"`
		Op            string               `json:"op"`
		Report        sqlite.RestoreReport `json:"report"`
	}
	if err := json.Unmarshal([]byte(restoreJSON), &restoreEnv); err != nil {
		t.Fatalf("restore --json invalid JSON: %v\n%s", err, restoreJSON)
	}
	if restoreEnv.SchemaVersion != core.SchemaVersion || restoreEnv.Op != "restore" {
		t.Fatalf("unexpected restore envelope: %+v", restoreEnv)
	}
	rep := restoreEnv.Report
	if rep.OldGeneration == "" || rep.NewGeneration == "" || rep.OldGeneration == rep.NewGeneration {
		t.Fatalf("expected rotated generation, got old=%q new=%q", rep.OldGeneration, rep.NewGeneration)
	}
	if rep.Stats.Posts != 3 || rep.Stats.Items != 1 {
		t.Fatalf("unexpected restored stats: %+v (want posts=3 items=1)", rep.Stats)
	}

	// Before reopening restored_wal, only board.db may exist (no staging dirs or sidecars).
	restoredDir := filepath.Join(home, "projects", "restored_wal")
	entries, err := os.ReadDir(restoredDir)
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", restoredDir, err)
	}
	if len(entries) != 1 || entries[0].Name() != "board.db" {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Fatalf("restored_wal dir entries = %v, want [board.db]", names)
	}

	// Run doctor --json on restored_wal and check journal_mode == wal.
	doc := runDoctorJSON(t, bin, home, "restored_wal")
	if !doc.Report.OK || doc.Report.Stats.Posts != 3 || doc.Report.Stats.Items != 1 {
		t.Fatalf("restored_wal doctor unexpected report: %+v", doc.Report)
	}
	jmCheck, found := findDoctorCheck(doc.Report, "journal_mode")
	if !found || !jmCheck.OK || jmCheck.Detail != "wal" {
		t.Fatalf("journal_mode check = found:%v %+v, want OK=true detail=wal", found, jmCheck)
	}

	// Read cursor_secret directly from restored_wal/board.db and verify exports redact it.
	restoredDBPath := filepath.Join(restoredDir, "board.db")
	secretDB, err := sql.Open("sqlite", testSQLiteDSN(restoredDBPath, url.Values{"mode": {"ro"}, "_pragma": {"query_only(1)"}}))
	if err != nil {
		t.Fatalf("sql.Open restored_wal: %v", err)
	}
	var cursorSecret string
	if err := secretDB.QueryRow(`SELECT cursor_secret FROM project_meta WHERE id = 1`).Scan(&cursorSecret); err != nil {
		_ = secretDB.Close()
		t.Fatalf("query cursor_secret: %v", err)
	}
	if err := secretDB.Close(); err != nil {
		t.Fatalf("close secretDB: %v", err)
	}
	if strings.TrimSpace(cursorSecret) == "" {
		t.Fatal("restored_wal cursor_secret is empty")
	}

	exportDir := t.TempDir()
	for _, tc := range []struct {
		format string
		name   string
	}{
		{format: "jsonl", name: "out.jsonl"},
		{format: "markdown", name: "out.md"},
	} {
		outPath := filepath.Join(exportDir, tc.name)
		exportJSON := mustRunOK(t, bin, home, "", "--project", "restored_wal", "export", "--format", tc.format, "--out", outPath, "--json")
		var exportEnv struct {
			SchemaVersion int                 `json:"schema_version"`
			Op            string              `json:"op"`
			Report        sqlite.ExportReport `json:"report"`
		}
		if err := json.Unmarshal([]byte(exportJSON), &exportEnv); err != nil {
			t.Fatalf("export %s --json invalid JSON: %v\n%s", tc.format, err, exportJSON)
		}
		if exportEnv.SchemaVersion != core.SchemaVersion || exportEnv.Op != "export" {
			t.Fatalf("unexpected export %s envelope: %+v", tc.format, exportEnv)
		}
		if exportEnv.Report.Stats.Posts != 3 || exportEnv.Report.Stats.Items != 1 {
			t.Fatalf("export %s stats = %+v, want posts=3 items=1", tc.format, exportEnv.Report.Stats)
		}
		if strings.Contains(exportJSON, cursorSecret) {
			t.Fatalf("export %s JSON stdout leaked cursor_secret", tc.format)
		}
		content, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatalf("read export %q: %v", outPath, err)
		}
		if strings.Contains(string(content), cursorSecret) {
			t.Fatalf("export %s file leaked cursor_secret", tc.format)
		}
		if !strings.Contains(string(content), "Lives only in WAL sidecar") {
			t.Fatalf("export %s file missing WAL-only post body", tc.format)
		}
	}

	// Restoring a corrupt backup fails cleanly with exit 2 and redacts staging dir path.
	corruptPath := filepath.Join(t.TempDir(), "corrupt.db")
	if err := os.WriteFile(corruptPath, []byte("not a valid sqlite database file"), 0o600); err != nil {
		t.Fatalf("write corrupt backup: %v", err)
	}
	corruptOut := runBinary(t, bin, home, "", "--project", "corrupt_target", "restore", "--from", corruptPath, "--json")
	if corruptOut.code != 2 {
		t.Fatalf("corrupt restore exit code = %d, want 2; stdout=%q stderr=%q", corruptOut.code, corruptOut.stdout, corruptOut.stderr)
	}
	if corruptOut.stdout != "" {
		t.Fatalf("corrupt restore wrote unexpected stdout: %q", corruptOut.stdout)
	}
	var errEnv struct {
		SchemaVersion int         `json:"schema_version"`
		Error         *core.Error `json:"error"`
	}
	if err := json.Unmarshal([]byte(corruptOut.stderr), &errEnv); err != nil {
		t.Fatalf("corrupt restore stderr invalid JSON: %v\n%s", err, corruptOut.stderr)
	}
	if errEnv.SchemaVersion != core.SchemaVersion || errEnv.Error == nil || errEnv.Error.Code != core.ErrInvalid {
		t.Fatalf("corrupt restore error envelope = %+v, want ErrInvalid", errEnv)
	}
	if !strings.Contains(errEnv.Error.Message, corruptPath) {
		t.Fatalf("corrupt restore error message %q does not mention source backup path %q", errEnv.Error.Message, corruptPath)
	}
	if strings.Contains(errEnv.Error.Message, ".esperanto-restore-") {
		t.Fatalf("corrupt restore error message leaked staging dir: %q", errEnv.Error.Message)
	}
	assertPathNotExist(t, filepath.Join(home, "projects", "corrupt_target"))
}

func TestEsperantoBinaryDirectToServeReuseIdentityContinuity(t *testing.T) {
	bin := buildEsperantoBinary(t)
	home := t.TempDir()
	const (
		syntheticToken = "synthetic-continuity-bearer-token-012345"
		requestID      = "req_continuity_1"
		postTitle      = "Idempotent continuity post"
		postBody       = "Body reused across direct and serve"
	)

	// 1. Seed local project atlas directly via CLI (--as codex).
	seedOut := mustRunOK(t, bin, home, "",
		"--project", "atlas", "--as", "codex",
		"post", "--title", "Seed post", "Initial direct seed",
	)
	if !strings.Contains(seedOut, "P0001") {
		t.Fatalf("seed post stdout missing P0001:\n%s", seedOut)
	}

	// Create a post with an explicit request ID so replay can be checked after serve starts.
	origPostJSON := mustRunOK(t, bin, home, "",
		"--project", "atlas", "--as", "codex", "--request-id", requestID,
		"post", "--title", postTitle, postBody, "--json",
	)
	var origPostRes core.Result
	if err := json.Unmarshal([]byte(origPostJSON), &origPostRes); err != nil {
		t.Fatalf("original post --json invalid JSON: %v\n%s", err, origPostJSON)
	}
	if origPostRes.SchemaVersion != core.SchemaVersion || origPostRes.Post == nil {
		t.Fatalf("original post --json missing post: %+v", origPostRes)
	}
	if origPostRes.Replayed {
		t.Fatalf("original post unexpectedly marked replayed: %+v", origPostRes)
	}
	origPostID := origPostRes.Post.ID
	if origPostID != "P0002" {
		t.Fatalf("original post ID = %q, want P0002", origPostID)
	}

	// Catchup and ack up to the returned cursor under direct CLI execution.
	directCatchupJSON := mustRunOK(t, bin, home, "",
		"--project", "atlas", "catchup", "--as", "codex", "--consumer", "review", "--json",
	)
	var directCatchup core.Result
	if err := json.Unmarshal([]byte(directCatchupJSON), &directCatchup); err != nil {
		t.Fatalf("direct catchup --json invalid JSON: %v\n%s", err, directCatchupJSON)
	}
	if len(directCatchup.Events) == 0 || strings.TrimSpace(directCatchup.Cursor) == "" {
		t.Fatalf("direct catchup expected non-empty events and cursor, got events=%d cursor=%q", len(directCatchup.Events), directCatchup.Cursor)
	}

	ackJSON := mustRunOK(t, bin, home, "",
		"--project", "atlas", "ack", "--as", "codex", "--consumer", "review", "--cursor", directCatchup.Cursor, "--json",
	)
	var ackRes core.Result
	if err := json.Unmarshal([]byte(ackJSON), &ackRes); err != nil {
		t.Fatalf("direct ack --json invalid JSON: %v\n%s", err, ackJSON)
	}
	if ackRes.AckedSeq <= 0 {
		t.Fatalf("direct ack_seq = %d, want > 0", ackRes.AckedSeq)
	}

	// 2. Start real `serve --token-stdin` subprocess on the same local project.
	serveSrv := startBackgroundServer(t, bin, home, syntheticToken+"\n",
		"--project", "atlas", "serve", "--addr", "127.0.0.1:0", "--token-stdin", "--json",
	)
	startup := serveSrv.startup
	if startup.SchemaVersion != core.SchemaVersion || startup.Mode != "serve" || startup.Project.Name != "atlas" {
		t.Fatalf("unexpected serve startup payload: %+v", startup)
	}
	if !strings.HasPrefix(startup.Origin, "http://127.0.0.1:") {
		t.Fatalf("unexpected serve origin: %q", startup.Origin)
	}
	if startup.Token != "" || strings.Contains(serveSrv.raw, syntheticToken) {
		t.Fatalf("serve startup echoed caller-provided token")
	}

	epPath := filepath.Join(home, "run", "atlas", "endpoint.json")
	ep, err := rt.ReadEndpoint(epPath)
	if err != nil {
		t.Fatalf("ReadEndpoint(%q): %v", epPath, err)
	}
	if ep.Mode != "serve" {
		t.Fatalf("endpoint.json mode = %q, want %q", ep.Mode, "serve")
	}
	if ep.Origin != startup.Origin {
		t.Fatalf("endpoint.json origin = %q, want %q", ep.Origin, startup.Origin)
	}
	if ep.Token == "" || ep.Token == syntheticToken {
		t.Fatalf("endpoint.json token must be non-empty and distinct from server bearer token (empty=%v)", ep.Token == "")
	}
	lockPath := filepath.Join(home, "run", "atlas", "backend.lock")
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("expected backend.lock to exist at %q while serve is running: %v", lockPath, err)
	}
	if locked, err := filelock.IsLocked(lockPath); err != nil || !locked {
		t.Fatalf("expected backend.lock at %q to be held while serve is running: locked=%v err=%v", lockPath, locked, err)
	}

	// 3. Local CLI catchup now reuses serve via endpoint.json localToken and preserves acked_seq.
	reusedCatchupJSON := mustRunOK(t, bin, home, "",
		"--project", "atlas", "catchup", "--as", "codex", "--consumer", "review", "--json",
	)
	var reusedCatchup core.Result
	if err := json.Unmarshal([]byte(reusedCatchupJSON), &reusedCatchup); err != nil {
		t.Fatalf("reused catchup --json invalid JSON: %v\n%s", err, reusedCatchupJSON)
	}
	if len(reusedCatchup.Events) != 0 {
		t.Fatalf("reused catchup returned %d events, want 0 (acked_seq=%d): %+v", len(reusedCatchup.Events), reusedCatchup.AckedSeq, reusedCatchup.Events)
	}
	if reusedCatchup.AckedSeq != ackRes.AckedSeq {
		t.Fatalf("reused catchup acked_seq = %d, want %d", reusedCatchup.AckedSeq, ackRes.AckedSeq)
	}

	// 4. Retrying the same --request-id via serve-reuse replays the original post with no duplicate.
	replayPostJSON := mustRunOK(t, bin, home, "",
		"--project", "atlas", "--as", "codex", "--request-id", requestID,
		"post", "--title", postTitle, postBody, "--json",
	)
	var replayPostRes core.Result
	if err := json.Unmarshal([]byte(replayPostJSON), &replayPostRes); err != nil {
		t.Fatalf("replay post --json invalid JSON: %v\n%s", err, replayPostJSON)
	}
	if !replayPostRes.Replayed {
		t.Fatalf("expected replayed=true on duplicate request_id %q, got %+v", requestID, replayPostRes)
	}
	if replayPostRes.Post == nil || replayPostRes.Post.ID != origPostID {
		t.Fatalf("replayed post = %+v, want ID %q", replayPostRes.Post, origPostID)
	}
	doc := runDoctorJSON(t, bin, home, "atlas")
	if !doc.Report.OK || doc.Report.Stats.Posts != 2 {
		t.Fatalf("atlas doctor after replay = %+v, want OK=true Posts=2", doc.Report)
	}

	// 5. Connect as remote server lab and verify remote principal remains isolated from host identity.
	connectJSON := mustRunOK(t, bin, home, syntheticToken+"\n",
		"connect", "lab", startup.Origin, "--token-stdin", "--json",
	)
	if strings.Contains(connectJSON, syntheticToken) {
		t.Fatalf("connect --json leaked token:\n%s", connectJSON)
	}
	remoteCatchupOut := runBinary(t, bin, home, "",
		"--project", "lab/atlas", "catchup", "--as", "codex", "--consumer", "review", "--json",
	)
	if remoteCatchupOut.code != 0 || remoteCatchupOut.stderr != "" {
		t.Fatalf("remote catchup failed: code=%d stdout=%q stderr=%q", remoteCatchupOut.code, remoteCatchupOut.stdout, remoteCatchupOut.stderr)
	}
	if strings.Contains(remoteCatchupOut.stdout, syntheticToken) || strings.Contains(remoteCatchupOut.stderr, syntheticToken) {
		t.Fatalf("remote catchup leaked bearer token")
	}
	var remoteCatchup core.Result
	if err := json.Unmarshal([]byte(remoteCatchupOut.stdout), &remoteCatchup); err != nil {
		t.Fatalf("remote catchup --json invalid JSON: %v\n%s", err, remoteCatchupOut.stdout)
	}
	if len(remoteCatchup.Events) == 0 {
		t.Fatalf("remote catchup returned 0 events; expected remote principal to remain isolated from local acked_seq=%d", ackRes.AckedSeq)
	}
	if remoteCatchup.AckedSeq != 0 {
		t.Fatalf("remote catchup acked_seq = %d, want 0", remoteCatchup.AckedSeq)
	}

	// 6. Case-mismatched project name exits 4 (conflict) and creates no run/Atlas directory.
	mismatchOut := runBinary(t, bin, home, "", "--project", "Atlas", "brief")
	if mismatchOut.code != 4 {
		t.Fatalf("case-mismatch brief exit code = %d, want 4; stdout=%q stderr=%q", mismatchOut.code, mismatchOut.stdout, mismatchOut.stderr)
	}
	if !strings.Contains(mismatchOut.stderr, "error [conflict]:") {
		t.Fatalf("case-mismatch brief stderr = %q, want conflict error", mismatchOut.stderr)
	}
	runEntries, err := os.ReadDir(filepath.Join(home, "run"))
	if err != nil {
		t.Fatalf("ReadDir(run): %v", err)
	}
	foundLower := false
	for _, entry := range runEntries {
		if entry.Name() == "Atlas" {
			t.Fatalf("unexpected run/Atlas entry created on case-mismatch brief: %v", runEntries)
		}
		if entry.Name() == "atlas" {
			foundLower = true
		}
	}
	if !foundLower {
		t.Fatalf("expected run/atlas entry to exist, got %v", runEntries)
	}

	// 7. connect with --token warns to use --token-stdin, succeeds, and does not echo the secret.
	warnOut := runBinary(t, bin, home, "",
		"connect", "warncheck", startup.Origin, "--token", syntheticToken,
	)
	if warnOut.code != 0 {
		t.Fatalf("connect --token exit code = %d, want 0; stdout=%q stderr=%q", warnOut.code, warnOut.stdout, warnOut.stderr)
	}
	if !strings.Contains(warnOut.stderr, "--token-stdin") {
		t.Fatalf("connect --token stderr missing --token-stdin warning: %q", warnOut.stderr)
	}
	if strings.Contains(warnOut.stderr, syntheticToken) || strings.Contains(warnOut.stdout, syntheticToken) {
		t.Fatalf("connect --token leaked token in output: stdout=%q stderr=%q", warnOut.stdout, warnOut.stderr)
	}

	// 8. Cleanly interrupt serve and assert exit 0.
	stopBackgroundServer(t, serveSrv, "serve")
	if strings.Contains(serveSrv.stderr.String(), syntheticToken) {
		t.Fatalf("serve stderr leaked caller-provided token")
	}
}

func TestEsperantoBinaryLegacyFTSRefsUpgradeAndPeriodicSearch(t *testing.T) {
	bin := buildEsperantoBinary(t)
	home := t.TempDir()

	// 1. Seed local project legacy via the real CLI.
	p1Out := mustRunOK(t, bin, home, "",
		"--project", "legacy", "--as", "human",
		"post", "--ref", "alpha", "--ref", "beta",
		"Baseline legacy refs note with aaa decoy",
	)
	if !strings.Contains(p1Out, "P0001") {
		t.Fatalf("post P0001 stdout missing P0001:\n%s", p1Out)
	}
	p2Out := mustRunOK(t, bin, home, "",
		"--project", "legacy", "--as", "human",
		"post", "Periodic marker aaaaaaaaaaaa and ----",
	)
	if !strings.Contains(p2Out, "P0002") {
		t.Fatalf("post P0002 stdout missing P0002:\n%s", p2Out)
	}

	// 2. Simulate a pre-M35 database by storing space-joined refs in posts_fts.
	dbPath := filepath.Join(home, "projects", "legacy", "board.db")
	db, err := sql.Open("sqlite", testSQLiteDSN(dbPath, url.Values{"_pragma": {"busy_timeout(5000)"}}))
	if err != nil {
		t.Fatalf("sql.Open legacy db: %v", err)
	}
	db.SetMaxOpenConns(1)
	closed := false
	defer func() {
		if !closed {
			_ = db.Close()
		}
	}()
	res, err := db.Exec(`UPDATE posts_fts SET refs = 'alpha beta' WHERE post_id = 'P0001'`)
	if err != nil {
		t.Fatalf("update P0001 posts_fts.refs: %v", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		t.Fatalf("RowsAffected updating P0001 posts_fts.refs: %v", err)
	}
	if affected != 1 {
		t.Fatalf("updated %d posts_fts rows for P0001, want 1", affected)
	}
	closed = true
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	// 3. Doctor reports OK overall with a warning on fts_sync in both JSON and text modes.
	legacyDoc := runDoctorJSON(t, bin, home, "legacy")
	if !legacyDoc.Report.OK {
		t.Fatalf("legacy doctor report.OK = false, want true: %+v", legacyDoc.Report)
	}
	legacyFTS, found := findDoctorCheck(legacyDoc.Report, "fts_sync")
	if !found {
		t.Fatalf("legacy doctor missing fts_sync check: %+v", legacyDoc.Report.Checks)
	}
	if legacyFTS.Severity != "warn" || legacyFTS.OK {
		t.Fatalf("legacy fts_sync = %+v, want Severity=warn OK=false", legacyFTS)
	}

	legacyDocText := runBinary(t, bin, home, "", "--project", "legacy", "doctor")
	if legacyDocText.code != 0 || legacyDocText.stderr != "" {
		t.Fatalf("legacy doctor text failed: code=%d stdout=%q stderr=%q", legacyDocText.code, legacyDocText.stdout, legacyDocText.stderr)
	}
	hasFTSWarnLine := false
	for line := range strings.SplitSeq(legacyDocText.stdout, "\n") {
		if strings.Contains(line, "fts_sync") && strings.Contains(line, "warn") {
			hasFTSWarnLine = true
			break
		}
	}
	if !hasFTSWarnLine {
		t.Fatalf("legacy doctor text output missing line containing both %q and %q:\n%s", "fts_sync", "warn", legacyDocText.stdout)
	}

	// 4. Backup legacy and restore into upgraded; restore must rebuild posts_fts.
	backupPath := filepath.Join(t.TempDir(), "legacy-backup.db")
	mustRunOK(t, bin, home, "", "--project", "legacy", "backup", backupPath)
	mustRunOK(t, bin, home, "", "--project", "upgraded", "restore", backupPath)

	upgradedDoc := runDoctorJSON(t, bin, home, "upgraded")
	if !upgradedDoc.Report.OK {
		t.Fatalf("upgraded doctor report.OK = false, want true: %+v", upgradedDoc.Report)
	}
	upgradedFTS, found := findDoctorCheck(upgradedDoc.Report, "fts_sync")
	if !found {
		t.Fatalf("upgraded doctor missing fts_sync check: %+v", upgradedDoc.Report.Checks)
	}
	if upgradedFTS.Severity != "ok" || !upgradedFTS.OK {
		t.Fatalf("upgraded fts_sync = %+v, want Severity=ok OK=true", upgradedFTS)
	}

	// 5. Verify cross-ref phrase isolation, individual ref search, and periodic search.
	runSearch := func(query string) []core.Post {
		t.Helper()
		out := mustRunOK(t, bin, home, "", "--project", "upgraded", "search", query, "--json")
		var sr core.Result
		if err := json.Unmarshal([]byte(out), &sr); err != nil {
			t.Fatalf("search %q --json invalid JSON: %v\n%s", query, err, out)
		}
		if sr.SchemaVersion != core.SchemaVersion {
			t.Fatalf("search %q schema_version = %d, want %d", query, sr.SchemaVersion, core.SchemaVersion)
		}
		return sr.Posts
	}

	if posts := runSearch(`"alpha beta"`); len(posts) != 0 {
		t.Fatalf(`search '"alpha beta"' returned %d posts, want 0: %+v`, len(posts), posts)
	}
	for _, q := range []string{"alpha", "beta"} {
		posts := runSearch(q)
		if len(posts) != 1 || posts[0].ID != "P0001" {
			t.Fatalf("search %q returned %+v, want only P0001", q, posts)
		}
	}
	if posts := runSearch("aaaaaaaaaaaa"); len(posts) != 1 || posts[0].ID != "P0002" {
		t.Fatalf("search %q returned %+v, want only P0002", "aaaaaaaaaaaa", posts)
	}

	dashOut := mustRunOK(t, bin, home, "", "--project", "upgraded", "search", "--json", "--", "----")
	var dashRes core.Result
	if err := json.Unmarshal([]byte(dashOut), &dashRes); err != nil {
		t.Fatalf("search --json -- %q invalid JSON: %v\n%s", "----", err, dashOut)
	}
	if dashRes.SchemaVersion != core.SchemaVersion {
		t.Fatalf("search --json -- %q schema_version = %d, want %d", "----", dashRes.SchemaVersion, core.SchemaVersion)
	}
	if len(dashRes.Posts) != 1 || dashRes.Posts[0].ID != "P0002" {
		t.Fatalf("search --json -- %q returned %+v, want only P0002", "----", dashRes.Posts)
	}
}

func TestEsperantoBinaryM44CaseCollisionAndEmptyTokenRegressions(t *testing.T) {
	bin := buildEsperantoBinary(t)
	home := t.TempDir()

	// 1. Seed local project atlas via the real CLI.
	const seedTitle = "Seeded Atlas Entry"
	const seedBody = "m44-seeded-body-marker"
	p1Out := mustRunOK(t, bin, home, "",
		"--project", "atlas", "--as", "human",
		"post", "--title", seedTitle, seedBody,
	)
	if !strings.Contains(p1Out, "P0001") {
		t.Fatalf("post stdout missing P0001:\n%s", p1Out)
	}

	// 2. Case-mismatched project commands must exit 4 (conflict), leave run/Atlas
	// absent, never read atlas/board.db, and never create backup/export outputs.
	dbPath := filepath.Join(home, "projects", "atlas", "board.db")
	dbInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat seeded db %q: %v", dbPath, err)
	}
	origPerm := dbInfo.Mode().Perm()
	restored := false
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		if err := os.Chmod(dbPath, 0); err != nil {
			t.Fatalf("chmod 0 %q: %v", dbPath, err)
		}
		restorePerm := func() {
			if !restored {
				restored = true
				_ = os.Chmod(dbPath, origPerm)
			}
		}
		t.Cleanup(restorePerm)
		defer restorePerm()
	}

	outDir := t.TempDir()
	backupPath := filepath.Join(outDir, "atlas-backup.db")
	exportPath := filepath.Join(outDir, "atlas-export.jsonl")

	caseCases := []struct {
		name string
		args []string
	}{
		{name: "brief", args: []string{"--project", "Atlas", "brief"}},
		{name: "backup", args: []string{"--project", "Atlas", "backup", backupPath}},
		{name: "export", args: []string{"--project", "Atlas", "export", exportPath}},
		{name: "doctor", args: []string{"--project", "Atlas", "doctor"}},
	}
	for _, tc := range caseCases {
		t.Run("case_collision_"+tc.name, func(t *testing.T) {
			out := runBinary(t, bin, home, "", tc.args...)
			if out.code != 4 {
				t.Fatalf("esperanto %v exit code = %d, want 4; stdout=%q stderr=%q", tc.args, out.code, out.stdout, out.stderr)
			}
			if out.stdout != "" {
				t.Fatalf("esperanto %v wrote unexpected stdout: %q", tc.args, out.stdout)
			}
			if !strings.Contains(out.stderr, "error [conflict]:") {
				t.Fatalf("esperanto %v stderr = %q, want conflict error", tc.args, out.stderr)
			}
			if strings.Contains(out.stderr, seedTitle) || strings.Contains(out.stderr, seedBody) {
				t.Fatalf("esperanto %v leaked seeded board content in stderr: %q", tc.args, out.stderr)
			}
			assertNoExactDirEntry(t, filepath.Join(home, "run"), "Atlas")
			assertNoExactDirEntry(t, filepath.Join(home, "projects"), "Atlas")
		})
	}
	assertPathNotExist(t, backupPath)
	assertPathNotExist(t, exportPath)

	// Restore db permissions before testing token validation so failures come
	// strictly from flag validation rather than filesystem permissions.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		if err := os.Chmod(dbPath, origPerm); err != nil {
			t.Fatalf("restore chmod %o on %q: %v", origPerm, dbPath, err)
		}
		restored = true
	}

	// 3. serve with explicit empty --token "" exits 2 (invalid) without starting
	// or auto-generating a token.
	serveOut := runBinary(t, bin, home, "", "--project", "atlas", "serve", "--token", "")
	if serveOut.code != 2 {
		t.Fatalf("serve --token \"\" exit code = %d, want 2; stdout=%q stderr=%q", serveOut.code, serveOut.stdout, serveOut.stderr)
	}
	if serveOut.stdout != "" {
		t.Fatalf("serve --token \"\" wrote unexpected stdout: %q", serveOut.stdout)
	}
	if !strings.Contains(serveOut.stderr, "error [invalid]:") {
		t.Fatalf("serve --token \"\" stderr = %q, want invalid error", serveOut.stderr)
	}
	if strings.Contains(serveOut.stderr, "Generated bearer token") || strings.Contains(serveOut.stderr, "Serving project") {
		t.Fatalf("serve --token \"\" unexpectedly started or generated a token: %q", serveOut.stderr)
	}
	assertPathNotExist(t, filepath.Join(home, "run", "atlas", "endpoint.json"))
	assertPathNotExist(t, filepath.Join(home, "run", "atlas", "backend.lock"))

	// 4. connect with --token "" and --token-stdin exits 2 (invalid).
	connectOut := runBinary(t, bin, home, "",
		"connect", "lab", "http://127.0.0.1:8765", "--token", "", "--token-stdin",
	)
	if connectOut.code != 2 {
		t.Fatalf("connect --token \"\" --token-stdin exit code = %d, want 2; stdout=%q stderr=%q", connectOut.code, connectOut.stdout, connectOut.stderr)
	}
	if connectOut.stdout != "" {
		t.Fatalf("connect --token \"\" --token-stdin wrote unexpected stdout: %q", connectOut.stdout)
	}
	if !strings.Contains(connectOut.stderr, "error [invalid]:") {
		t.Fatalf("connect --token \"\" --token-stdin stderr = %q, want invalid error", connectOut.stderr)
	}
	assertPathNotExist(t, filepath.Join(home, "config.json"))

	// 5. restore from a missing backup exits 3 (not_found) and leaves no
	// run/newproj/backend.lock behind.
	missingBackup := filepath.Join(t.TempDir(), "missing.db")
	restoreOut := runBinary(t, bin, home, "", "--project", "newproj", "restore", missingBackup)
	if restoreOut.code != 3 {
		t.Fatalf("restore missing backup exit code = %d, want 3; stdout=%q stderr=%q", restoreOut.code, restoreOut.stdout, restoreOut.stderr)
	}
	if restoreOut.stdout != "" {
		t.Fatalf("restore missing backup wrote unexpected stdout: %q", restoreOut.stdout)
	}
	if !strings.Contains(restoreOut.stderr, "error [not_found]:") {
		t.Fatalf("restore missing backup stderr = %q, want not_found error", restoreOut.stderr)
	}
	assertPathNotExist(t, filepath.Join(home, "run", "newproj", "backend.lock"))
	assertPathNotExist(t, filepath.Join(home, "projects", "newproj", "board.db"))
}

// assertNoExactDirEntry fails if dir contains an entry whose exact name matches
// want (case-sensitive even on case-insensitive filesystems such as APFS).
func assertNoExactDirEntry(t *testing.T, dir, want string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", dir, err)
	}
	for _, entry := range entries {
		if entry.Name() == want {
			t.Fatalf("unexpected exact entry %q in %q", want, dir)
		}
	}
}

func TestEsperantoBinaryReopenReasonRegressionVsFollowup(t *testing.T) {
	bin := buildEsperantoBinary(t)
	home := t.TempDir()

	runOK := func(args ...string) string {
		t.Helper()
		return mustRunOK(t, bin, home, "", args...)
	}
	runJSON := func(args ...string) core.Result {
		t.Helper()
		out := runOK(append(args, "--json")...)
		var r core.Result
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("decode JSON for %v: %v\n%s", args, err, out)
		}
		return r
	}
	doctorStats := func() (openItems, unverifiedItems int) {
		t.Helper()
		out := runOK("--project", "atlas", "doctor", "--json")
		var doc struct {
			Report struct {
				OK    bool `json:"ok"`
				Stats struct {
					OpenItems       int `json:"open_items"`
					UnverifiedItems int `json:"unverified_items"`
				} `json:"stats"`
			} `json:"report"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("decode doctor JSON: %v\n%s", err, out)
		}
		if !doc.Report.OK {
			t.Fatalf("doctor report.ok=false: %s", out)
		}
		return doc.Report.Stats.OpenItems, doc.Report.Stats.UnverifiedItems
	}

	// post -> ask -> reply -> respond -> verify -> resolve -> ack
	runJSON("--project", "atlas", "--as", "owner", "post", "Initial proposal")
	runJSON("--project", "atlas", "--as", "owner", "ask", "P0001", "--to", "agent", "Verify behavior")
	runJSON("--project", "atlas", "--as", "agent", "reply", "P0001", "Evidence reply")
	runJSON("--project", "atlas", "--as", "agent", "respond", "I001", "--post", "P0002", "--note", "Addressed")
	runJSON("--project", "atlas", "--as", "owner", "verify", "I001", "--evidence", "P0002", "--note", "Checked")
	runJSON("--project", "atlas", "--as", "owner", "resolve", "I001", "--disposition", "ACCEPT", "--note", "Closed")

	cu0 := runJSON("--project", "atlas", "--as", "agent", "catchup", "--consumer", "dogfood")
	if cu0.Cursor == "" {
		t.Fatalf("expected non-empty cursor from initial catchup")
	}
	runJSON("--project", "atlas", "--as", "agent", "ack", "--consumer", "dogfood", "--cursor", cu0.Cursor)

	// Default reopen (regression) after ACK.
	reopenOut := runOK("--project", "atlas", "--as", "owner", "reopen", "I001", "--note", "Regression reproduced")
	if !strings.Contains(reopenOut, "OPEN [NEEDS RE-VERIFY; prev by owner via P0002]") {
		t.Fatalf("reopen text unexpected:\n%s", reopenOut)
	}
	cu1Text := runOK("--project", "atlas", "--as", "agent", "catchup", "--consumer", "dogfood")
	if !strings.Contains(cu1Text, "OPEN [NEEDS RE-VERIFY; prev by owner via P0002]") ||
		!strings.Contains(cu1Text, "regression: Regression reproduced") {
		t.Fatalf("catchup text after regression reopen unexpected:\n%s", cu1Text)
	}
	openN, unvN := doctorStats()
	if openN != 1 || unvN != 1 {
		t.Fatalf("doctor after regression reopen: open=%d unverified=%d, want 1/1", openN, unvN)
	}

	// Re-verify clears unverified count; resolve + followup reopen preserves Verified.
	runJSON("--project", "atlas", "--as", "owner", "verify", "I001", "--evidence", "P0002", "--note", "Re-checked")
	openN, unvN = doctorStats()
	if openN != 1 || unvN != 0 {
		t.Fatalf("doctor after re-verify: open=%d unverified=%d, want 1/0", openN, unvN)
	}
	runJSON("--project", "atlas", "--as", "owner", "resolve", "I001", "--disposition", "ACCEPT")
	cu1 := runJSON("--project", "atlas", "--as", "agent", "catchup", "--consumer", "dogfood")
	runJSON("--project", "atlas", "--as", "agent", "ack", "--consumer", "dogfood", "--cursor", cu1.Cursor)

	bad := runBinary(t, bin, home, "", "--project", "atlas", "--as", "owner", "reopen", "I001", "--reason", "invalid", "--json")
	if bad.code != 2 {
		t.Fatalf("invalid reopen --reason exit=%d, want 2; stderr=%s", bad.code, bad.stderr)
	}

	runJSON("--project", "atlas", "--as", "owner", "reopen", "I001", "--reason", "followup", "--note", "Add context")
	cu2Text := runOK("--project", "atlas", "--as", "agent", "catchup", "--consumer", "dogfood")
	if !strings.Contains(cu2Text, "OPEN [VERIFIED by owner via P0002]") ||
		!strings.Contains(cu2Text, "followup: Add context") {
		t.Fatalf("catchup text after followup reopen unexpected:\n%s", cu2Text)
	}
	openN, unvN = doctorStats()
	if openN != 1 || unvN != 0 {
		t.Fatalf("doctor after followup reopen: open=%d unverified=%d, want 1/0", openN, unvN)
	}
}
