package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/1942ILSX/Esperanto/internal/config"
	"github.com/1942ILSX/Esperanto/internal/config/fileconfig"
	"github.com/1942ILSX/Esperanto/internal/core"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
)

const (
	benchPostCount     = 10000
	benchItemCount     = 200
	benchWarmRuns      = 15
	benchBriefTargetMS = 250.0
	benchSearchTgtMS   = 500.0
)

type benchCommandSpec struct {
	label      string
	args       []string
	targetMS   float64
	wantMinHit int
}

type benchTiming struct {
	path     string
	cmd      string
	coldMS   float64
	minMS    float64
	p50MS    float64
	p95MS    float64
	maxMS    float64
	targetMS float64
	pass     bool
}

func buildEsperantoBinary(t *testing.T) string {
	t.Helper()
	name := "esperanto"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), name)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx, "go", "build", "-o", binPath, "../../cmd/esperanto")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go build esperanto binary: %v\nstderr=%s", err, stderr.String())
	}
	return binPath
}

func seedBench10kProject(t *testing.T, paths config.Paths, projectName string) {
	t.Helper()
	start := time.Now()
	dbPath, err := sqlite.ProjectDB(paths.Home, projectName)
	if err != nil {
		t.Fatalf("ProjectDB(%q): %v", projectName, err)
	}
	store, err := sqlite.Open(dbPath, sqlite.OpenOptions{
		Name:            projectName,
		CreateIfMissing: true,
	})
	if err != nil {
		t.Fatalf("sqlite.Open(%q): %v", projectName, err)
	}
	defer func() {
		if cerr := store.Close(); cerr != nil {
			t.Errorf("store.Close: %v", cerr)
		}
	}()

	tracks := []string{"search", "design", "eval", "inbox"}
	kinds := []string{core.KindNote, core.KindProposal, core.KindDecision, core.KindEvidence}
	authors := []string{"alice", "bob", "codex", "reviewer"}
	baseTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	ctx := context.Background()
	if err := store.Write(ctx, func(tx core.WriteTx) error {
		for _, tr := range tracks {
			if err := tx.EnsureTrack(tr); err != nil {
				return err
			}
		}

		// Positions for exact searchable markers (non-superseded).
		markerAntiAir := map[int]bool{100: true, 2100: true, 4100: true, 6100: true, 8100: true}
		markerAbbr := map[int]bool{
			250: true, 1250: true, 2250: true, 3250: true, 4250: true,
			5250: true, 6250: true, 7250: true, 8250: true, 9250: true,
		}

		postIDs := make([]string, 0, benchPostCount)
		// Map from root index (i) to post ID for ~5% revisions.
		reviseTargets := make([]struct {
			idx    int
			postID string
			track  string
			kind   string
		}, 0, benchPostCount/20)

		for i := range benchPostCount {
			postID, _, err := tx.NextPostID()
			if err != nil {
				return err
			}
			ts := baseTime.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano)
			track := tracks[i%len(tracks)]
			kind := kinds[i%len(kinds)]
			author := authors[i%len(authors)]

			title := fmt.Sprintf("Synthetic note %05d (%s)", i+1, track)
			body := fmt.Sprintf("Synthetic benchmark entry #%05d covering track=%s kind=%s with structured discussion payload for latency measurement.", i+1, track, kind)
			if markerAntiAir[i] {
				title = fmt.Sprintf("防空基线样本 %05d", i+1)
				body = fmt.Sprintf("第七回合对空不足与漏怪 R14 Fill 基准记录 #%05d", i+1)
			} else if markerAbbr[i] {
				title = fmt.Sprintf("缩写召回测试 %05d", i+1)
				body = fmt.Sprintf("英文缩写搜索精度测试记录 #%05d 用于验证中文与短词索引", i+1)
			}

			p := core.Post{
				ID:        postID,
				Author:    author,
				CreatedAt: ts,
				Title:     title,
				Kind:      kind,
				Track:     track,
				Body:      body,
				RootID:    postID,
				CurrentID: postID,
				Version:   1,
			}

			// Make every 5th post a reply to an earlier active post.
			if i >= 10 && i%5 == 0 {
				parentID := postIDs[i-7]
				p.ParentID = parentID
				p.Relation = core.RelReply
				p.RootID = parentID
			}

			// Make ~5% of posts revisions superseding an earlier root post.
			if len(reviseTargets) > 0 && i%20 == 19 {
				tgt := reviseTargets[len(reviseTargets)-1]
				reviseTargets = reviseTargets[:len(reviseTargets)-1]
				p.Supersedes = tgt.postID
				p.Relation = core.RelSupersedes
				p.RootID = tgt.postID
				p.ParentID = ""
				p.Track = tgt.track
				p.Kind = tgt.kind
			}

			if err := tx.InsertPost(p); err != nil {
				return err
			}
			if p.ParentID != "" {
				if err := tx.InsertRelation(core.Relation{
					FromID:    p.ID,
					ToID:      p.ParentID,
					Kind:      core.RelReply,
					CreatedAt: ts,
				}); err != nil {
					return err
				}
			}
			if p.Supersedes != "" {
				if err := tx.UpdatePostSupersede(p.Supersedes, p.RootID, p.ID); err != nil {
					return err
				}
				if err := tx.InsertRelation(core.Relation{
					FromID:    p.ID,
					ToID:      p.Supersedes,
					Kind:      core.RelSupersedes,
					CreatedAt: ts,
				}); err != nil {
					return err
				}
			}

			evOp := core.OpPost
			if p.Supersedes != "" {
				evOp = core.OpRevise
			} else if p.ParentID != "" {
				evOp = core.OpReply
			}
			if _, err := tx.AppendEvent(core.Event{
				Op:            evOp,
				Actor:         author,
				Target:        postID,
				TargetVersion: 1,
				CreatedAt:     ts,
			}); err != nil {
				return err
			}

			postIDs = append(postIDs, postID)
			if i%20 == 1 && !markerAntiAir[i] && !markerAbbr[i] && p.ParentID == "" && p.Supersedes == "" {
				reviseTargets = append(reviseTargets, struct {
					idx    int
					postID string
					track  string
					kind   string
				}{idx: i, postID: postID, track: track, kind: kind})
			}
		}

		statuses := []string{
			core.StatusOpen,
			core.StatusClaimed,
			core.StatusResponded,
			core.StatusResolved,
		}
		for i := range benchItemCount {
			itemID, _, err := tx.NextItemID()
			if err != nil {
				return err
			}
			postID := postIDs[(i*47)%len(postIDs)]
			ts := baseTime.Add(time.Duration(benchPostCount+i) * time.Second).Format(time.RFC3339Nano)
			status := statuses[i%len(statuses)]
			verified := i%2 == 0
			item := core.Item{
				ID:        itemID,
				PostID:    postID,
				Author:    authors[i%len(authors)],
				CreatedAt: ts,
				UpdatedAt: ts,
				Track:     tracks[i%len(tracks)],
				Kind:      core.ItemReview,
				Body:      fmt.Sprintf("Synthetic review item #%03d status=%s", i+1, status),
				Recipient: "codex",
				Status:    status,
				Verified:  verified,
				Version:   1,
			}
			if status != core.StatusOpen {
				item.Claimant = "codex"
			}
			if status == core.StatusResolved {
				item.Disposition = core.DispositionAccept
				item.ResolvedBy = "alice"
				item.ResolvedAt = ts
			}
			if verified {
				item.EvidenceID = postID
				item.EvidenceIDs = []string{postID}
				item.VerifiedBy = "reviewer"
				item.VerifiedAt = ts
			}
			if err := tx.InsertItem(item); err != nil {
				return err
			}
			if _, err := tx.AppendEvent(core.Event{
				Op:            core.OpAsk,
				Actor:         item.Author,
				Target:        itemID,
				TargetVersion: 1,
				CreatedAt:     ts,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("bulk seed 10k posts: %v", err)
	}
	t.Logf("seeded %d posts and %d items in %s", benchPostCount, benchItemCount, time.Since(start).Round(time.Millisecond))
}

func benchIsolatedEnv(home string) []string {
	src := os.Environ()
	env := make([]string, 0, len(src)+2)
	for _, kv := range src {
		k, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(k, "ESPERANTO_HOME") ||
			strings.EqualFold(k, "ESPERANTO_PROJECT") ||
			strings.EqualFold(k, "HTTP_PROXY") ||
			strings.EqualFold(k, "HTTPS_PROXY") ||
			strings.EqualFold(k, "ALL_PROXY") ||
			strings.EqualFold(k, "NO_PROXY") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "ESPERANTO_HOME="+home, "NO_PROXY=127.0.0.1,localhost")
}

func runBenchSubprocess(t *testing.T, binPath, home string, args []string) (float64, core.Result) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath, args...)
	cmd.Env = benchIsolatedEnv(home)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err := cmd.Run()
	elapsedMS := float64(time.Since(start)) / float64(time.Millisecond)
	if err != nil {
		t.Fatalf("exec %v failed after %.2fms: %v\nstdout=%s\nstderr=%s", args, elapsedMS, err, stdout.String(), stderr.String())
	}
	var res core.Result
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatalf("exec %v invalid JSON: %v\nstdout=%s", args, err, stdout.String())
	}
	return elapsedMS, res
}

func percentileMS(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(p*float64(len(sorted)-1) + 0.5)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func measurePath(t *testing.T, pathLabel, binPath, home, projectRef string, specs []benchCommandSpec) []benchTiming {
	t.Helper()
	out := make([]benchTiming, 0, len(specs))
	for _, sp := range specs {
		fullArgs := append([]string{"--project", projectRef}, sp.args...)
		coldMS, firstRes := runBenchSubprocess(t, binPath, home, fullArgs)
		if sp.wantMinHit > 0 && firstRes.Total < sp.wantMinHit {
			t.Fatalf("%s / %s: search total = %d, want >= %d", pathLabel, sp.label, firstRes.Total, sp.wantMinHit)
		}

		warm := make([]float64, benchWarmRuns)
		for i := range benchWarmRuns {
			ms, _ := runBenchSubprocess(t, binPath, home, fullArgs)
			warm[i] = ms
		}
		sort.Float64s(warm)

		timing := benchTiming{
			path:     pathLabel,
			cmd:      sp.label,
			coldMS:   coldMS,
			minMS:    warm[0],
			p50MS:    percentileMS(warm, 0.50),
			p95MS:    percentileMS(warm, 0.95),
			maxMS:    warm[len(warm)-1],
			targetMS: sp.targetMS,
			pass:     percentileMS(warm, 0.95) <= sp.targetMS,
		}
		if !timing.pass {
			t.Logf("WARNING: %s | %s p95=%.1fms exceeds target %.0fms (cold=%.1fms p50=%.1fms max=%.1fms)",
				timing.path, timing.cmd, timing.p95MS, timing.targetMS, timing.coldMS, timing.p50MS, timing.maxMS)
		}
		out = append(out, timing)
	}
	return out
}

func TestBench10kPostsCLI(t *testing.T) {
	if os.Getenv("ESPERANTO_RUN_BENCH10K") != "1" {
		t.Skip("set ESPERANTO_RUN_BENCH10K=1 to run 10k-post CLI benchmark")
	}

	binPath := buildEsperantoBinary(t)
	hostHome := t.TempDir()
	hostPaths := config.Paths{Home: hostHome}
	seedBench10kProject(t, hostPaths, "atlas")

	specs := []benchCommandSpec{
		{label: "brief", args: []string{"brief", "--json"}, targetMS: benchBriefTargetMS},
		{label: "catchup", args: []string{"catchup", "--as", "codex", "--consumer", "bench", "--limit", "12", "--json"}, targetMS: benchBriefTargetMS},
		{label: `search "对空"`, args: []string{"search", "对空", "--json"}, targetMS: benchSearchTgtMS, wantMinHit: 5},
		{label: `search "第七回"`, args: []string{"search", "第七回", "--json"}, targetMS: benchSearchTgtMS, wantMinHit: 5},
		{label: `search "Fill"`, args: []string{"search", "Fill", "--json"}, targetMS: benchSearchTgtMS, wantMinHit: 5},
		{
			label:      `search "第七回 Fill 对空"`,
			args:       []string{"search", "第七回 Fill 对空", "--json"},
			targetMS:   benchSearchTgtMS,
			wantMinHit: 5,
		},
	}

	var rows []benchTiming

	// Path 1: Local Direct CLI.
	rows = append(rows, measurePath(t, "local-direct", binPath, hostHome, "atlas", specs)...)

	// Path 2: Local CLI reusing live StartUI backend.
	uiHandle, err := testModules().StartUI(context.Background(), UIOptions{
		Paths:        hostPaths,
		ProjectName:  "atlas",
		Addr:         "127.0.0.1:0",
		StartupGrace: 5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("StartUI: %v", err)
	}
	rows = append(rows, measurePath(t, "local-ui-reuse", binPath, hostHome, "atlas", specs)...)
	stopUICtx, cancelUI := context.WithTimeout(context.Background(), 5*time.Second)
	if err := uiHandle.Stop(stopUICtx); err != nil {
		cancelUI()
		t.Fatalf("uiHandle.Stop: %v", err)
	}
	cancelUI()

	// Path 3: Remote CLI (lab/atlas) talking to live StartServe.
	serveHandle, err := testModules().StartServe(context.Background(), ServeOptions{
		Paths:       hostPaths,
		ProjectName: "atlas",
		Addr:        "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("StartServe: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = serveHandle.Stop(stopCtx)
	})

	clientHome := t.TempDir()
	clientPaths := config.Paths{Home: clientHome}
	if err := fileconfig.SaveConfig(fileconfig.ConfigFile(clientPaths.Home), fileconfig.Config{
		Version: 1,
		Servers: map[string]config.ServerConfig{
			"lab": {Name: "lab", URL: serveHandle.Origin, Token: serveHandle.Token},
		},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	rows = append(rows, measurePath(t, "remote-serve", binPath, clientHome, "lab/atlas", specs)...)

	t.Logf("Benchmark environment: os=%s arch=%s go=%s posts=%d items=%d warm_runs=%d",
		runtime.GOOS, runtime.GOARCH, runtime.Version(), benchPostCount, benchItemCount, benchWarmRuns)
	t.Logf("%-15s | %-24s | %8s | %8s | %8s | %8s | %8s | %s",
		"Path", "Command", "Cold(ms)", "Min(ms)", "P50(ms)", "P95(ms)", "Max(ms)", "Target")
	t.Logf("----------------+--------------------------+----------+----------+----------+----------+----------+------------")
	for _, r := range rows {
		verdict := "PASS"
		if !r.pass {
			verdict = "WARN"
		}
		t.Logf("%-15s | %-24s | %8.1f | %8.1f | %8.1f | %8.1f | %8.1f | %s (<=%.0f)",
			r.path, r.cmd, r.coldMS, r.minMS, r.p50MS, r.p95MS, r.maxMS, verdict, r.targetMS)
	}
}
