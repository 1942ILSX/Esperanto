package runtime

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/config"
	"github.com/1942ILSX/Esperanto/internal/config/fileconfig"
	"github.com/1942ILSX/Esperanto/internal/core"
	"github.com/1942ILSX/Esperanto/internal/sqlite"
	"github.com/1942ILSX/Esperanto/internal/web"
)

const (
	soakWorkers       = 8
	soakStarterPosts  = 4
	soakPostsPerW     = 10
	soakRepliesPerW   = 1
	soakContestedCnt  = 4
	soakExpectedPosts = soakStarterPosts + soakWorkers*(soakPostsPerW+soakRepliesPerW)
)

type soakClaimOutcome struct {
	worker  int
	itemID  string
	won     bool
	errCode string
}

type soakWorkerResult struct {
	worker int
	claims []soakClaimOutcome
	err    error
}

func seedSoakProject(t *testing.T, paths config.Paths, projectName string) (core.Project, []string) {
	t.Helper()
	dbPath, err := paths.ProjectDB(projectName)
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
			t.Errorf("store.Close(%q): %v", projectName, cerr)
		}
	}()

	svc := core.NewService(store)
	ctx := core.WithIdentity(context.Background(), "seeder")

	starterBodies := []string{
		"第七回合对空不足，需要补充防空火力测试数据",
		"基准设计草案：多并发 WAL 读写隔离验证",
		"评估计划：8 客户端同时抢占同一待办事项",
		"补充说明：幂等 RequestID 重放必须返回同一帖子 ID",
	}
	postIDs := make([]string, 0, len(starterBodies))
	for i, body := range starterBodies {
		res, err := svc.Execute(ctx, core.Request{
			Op:        core.OpPost,
			Actor:     "seeder",
			Track:     "soak",
			Kind:      core.KindNote,
			Body:      body,
			RequestID: fmt.Sprintf("seed-post-%d", i+1),
		})
		if err != nil {
			t.Fatalf("seed post %d: %v", i+1, err)
		}
		if res.Post == nil {
			t.Fatalf("seed post %d returned nil Post", i+1)
		}
		postIDs = append(postIDs, res.Post.ID)
	}

	itemIDs := make([]string, 0, soakContestedCnt)
	for i := range soakContestedCnt {
		res, err := svc.Execute(ctx, core.Request{
			Op:        core.OpAsk,
			Actor:     "seeder",
			Target:    postIDs[i%len(postIDs)],
			To:        "any",
			Body:      fmt.Sprintf("contested review item %d", i+1),
			RequestID: fmt.Sprintf("seed-item-%d", i+1),
		})
		if err != nil {
			t.Fatalf("seed item %d: %v", i+1, err)
		}
		if res.Item == nil {
			t.Fatalf("seed item %d returned nil Item", i+1)
		}
		itemIDs = append(itemIDs, res.Item.ID)
	}

	return store.Project(), itemIDs
}

func runSoakWorker(
	ctx context.Context,
	exec core.Executor,
	worker int,
	prefix string,
	itemIDs []string,
	start <-chan struct{},
) soakWorkerResult {
	res := soakWorkerResult{
		worker: worker,
		claims: make([]soakClaimOutcome, 0, len(itemIDs)),
	}
	actor := fmt.Sprintf("client-%d", worker)
	consumer := fmt.Sprintf("consumer-%d", worker)

	<-start

	// Race to claim all contested items early to maximize contention.
	for _, itemID := range itemIDs {
		claimRes, err := exec.Execute(ctx, core.Request{
			Op:        core.OpClaim,
			Actor:     actor,
			Target:    itemID,
			RequestID: fmt.Sprintf("%s-w%d-claim-%s", prefix, worker, itemID),
		})
		if err == nil {
			if claimRes.Item == nil || claimRes.Item.Status != core.StatusClaimed || claimRes.Item.Claimant != actor {
				res.err = fmt.Errorf("worker %d claim %s returned unexpected item: %+v", worker, itemID, claimRes.Item)
				return res
			}
			res.claims = append(res.claims, soakClaimOutcome{worker: worker, itemID: itemID, won: true})
			continue
		}
		var ce *core.Error
		if errors.As(err, &ce) && ce != nil && ce.Code == core.ErrConflict {
			res.claims = append(res.claims, soakClaimOutcome{worker: worker, itemID: itemID, won: false, errCode: ce.Code})
			continue
		}
		res.err = fmt.Errorf("worker %d claim %s unexpected error: %w", worker, itemID, err)
		return res
	}

	// Submit 10 unique posts with distinct RequestIDs.
	type savedPost struct {
		reqID  string
		postID string
		body   string
	}
	var saved [2]savedPost
	for j := range soakPostsPerW {
		reqID := fmt.Sprintf("%s-w%d-p%d", prefix, worker, j)
		body := fmt.Sprintf("soak %s worker=%d seq=%d", prefix, worker, j)
		postRes, err := exec.Execute(ctx, core.Request{
			Op:        core.OpPost,
			Actor:     actor,
			Track:     "soak",
			Kind:      core.KindNote,
			Body:      body,
			RequestID: reqID,
		})
		if err != nil {
			res.err = fmt.Errorf("worker %d post %d: %w", worker, j, err)
			return res
		}
		if postRes.Replayed {
			res.err = fmt.Errorf("worker %d post %d unexpectedly marked replayed", worker, j)
			return res
		}
		if postRes.Post == nil || postRes.Post.ID == "" {
			res.err = fmt.Errorf("worker %d post %d returned nil/empty Post", worker, j)
			return res
		}
		if j == 2 {
			saved[0] = savedPost{reqID: reqID, postID: postRes.Post.ID, body: body}
		}
		if j == 7 {
			saved[1] = savedPost{reqID: reqID, postID: postRes.Post.ID, body: body}
		}
	}

	// Replay 2 of this worker's own RequestIDs.
	for idx, sp := range saved {
		replayRes, err := exec.Execute(ctx, core.Request{
			Op:        core.OpPost,
			Actor:     actor,
			Track:     "soak",
			Kind:      core.KindNote,
			Body:      sp.body,
			RequestID: sp.reqID,
		})
		if err != nil {
			res.err = fmt.Errorf("worker %d replay %d (%s): %w", worker, idx, sp.reqID, err)
			return res
		}
		if !replayRes.Replayed {
			res.err = fmt.Errorf("worker %d replay %d (%s): Replayed=false, want true", worker, idx, sp.reqID)
			return res
		}
		if replayRes.Post == nil || replayRes.Post.ID != sp.postID {
			res.err = fmt.Errorf("worker %d replay %d (%s): got post %+v, want ID=%s", worker, idx, sp.reqID, replayRes.Post, sp.postID)
			return res
		}
	}

	// Submit 1 reply to starter P0001.
	replyRes, err := exec.Execute(ctx, core.Request{
		Op:        core.OpReply,
		Actor:     actor,
		Target:    "P0001",
		Track:     "soak",
		Kind:      core.KindNote,
		Body:      fmt.Sprintf("soak %s reply from worker=%d", prefix, worker),
		RequestID: fmt.Sprintf("%s-w%d-reply", prefix, worker),
	})
	if err != nil {
		res.err = fmt.Errorf("worker %d reply: %w", worker, err)
		return res
	}
	if replyRes.Post == nil || replyRes.Post.ParentID != "P0001" {
		res.err = fmt.Errorf("worker %d reply returned unexpected post: %+v", worker, replyRes.Post)
		return res
	}

	// Submit 1 search ("对空").
	searchRes, err := exec.Execute(ctx, core.Request{
		Op:    core.OpSearch,
		Actor: actor,
		Query: "对空",
	})
	if err != nil {
		res.err = fmt.Errorf("worker %d search: %w", worker, err)
		return res
	}
	if searchRes.Total < 1 {
		res.err = fmt.Errorf("worker %d search %q returned Total=%d, want >= 1", worker, "对空", searchRes.Total)
		return res
	}

	// Submit 1 brief.
	if _, err := exec.Execute(ctx, core.Request{
		Op:    core.OpBrief,
		Actor: actor,
	}); err != nil {
		res.err = fmt.Errorf("worker %d brief: %w", worker, err)
		return res
	}

	// Submit 1 catchup + ack with this worker's own consumer.
	catchupRes, err := exec.Execute(ctx, core.Request{
		Op:       core.OpCatchup,
		Actor:    actor,
		Consumer: consumer,
		Limit:    50,
	})
	if err != nil {
		res.err = fmt.Errorf("worker %d catchup: %w", worker, err)
		return res
	}
	if catchupRes.Cursor == "" {
		res.err = fmt.Errorf("worker %d catchup returned empty cursor", worker)
		return res
	}
	if _, err := exec.Execute(ctx, core.Request{
		Op:        core.OpAck,
		Actor:     actor,
		Consumer:  consumer,
		Cursor:    catchupRes.Cursor,
		RequestID: fmt.Sprintf("%s-w%d-ack", prefix, worker),
	}); err != nil {
		res.err = fmt.Errorf("worker %d ack: %w", worker, err)
		return res
	}

	return res
}

func assertSoakInvariants(t *testing.T, paths config.Paths, projectName string, itemIDs []string, results []soakWorkerResult) {
	t.Helper()
	for _, wr := range results {
		if wr.err != nil {
			t.Errorf("worker %d failed: %v", wr.worker, wr.err)
		}
	}
	if t.Failed() {
		t.FailNow()
	}

	winners := make(map[string]int, len(itemIDs))
	conflicts := make(map[string]int, len(itemIDs))
	winnerActor := make(map[string]string, len(itemIDs))
	for _, wr := range results {
		for _, c := range wr.claims {
			if c.won {
				winners[c.itemID]++
				winnerActor[c.itemID] = fmt.Sprintf("client-%d", wr.worker)
			} else if c.errCode == core.ErrConflict {
				conflicts[c.itemID]++
			}
		}
	}
	for _, itemID := range itemIDs {
		if winners[itemID] != 1 {
			t.Errorf("item %s claim winners = %d, want 1", itemID, winners[itemID])
		}
		if conflicts[itemID] != soakWorkers-1 {
			t.Errorf("item %s claim conflicts = %d, want %d", itemID, conflicts[itemID], soakWorkers-1)
		}
	}

	dbPath, err := paths.ProjectDB(projectName)
	if err != nil {
		t.Fatalf("ProjectDB(%q): %v", projectName, err)
	}
	store, err := sqlite.Open(dbPath, sqlite.OpenOptions{Name: projectName, CreateIfMissing: false})
	if err != nil {
		t.Fatalf("sqlite.Open(%q): %v", projectName, err)
	}
	defer func() {
		_ = store.Close()
	}()

	ctx := context.Background()
	svc := core.NewService(store)

	listRes, err := svc.Execute(ctx, core.Request{Op: core.OpListPosts, IncludeHistory: true, Limit: 200})
	if err != nil {
		t.Fatalf("list_posts: %v", err)
	}
	if listRes.Total != soakExpectedPosts {
		t.Errorf("post count = %d, want %d", listRes.Total, soakExpectedPosts)
	}

	for _, itemID := range itemIDs {
		showRes, err := svc.Execute(ctx, core.Request{Op: core.OpShow, Target: itemID})
		if err != nil {
			t.Fatalf("show %s: %v", itemID, err)
		}
		if showRes.Item == nil {
			t.Fatalf("show %s returned nil Item", itemID)
		}
		if showRes.Item.Status != core.StatusClaimed {
			t.Errorf("item %s status = %q, want %q", itemID, showRes.Item.Status, core.StatusClaimed)
		}
		if showRes.Item.Claimant != winnerActor[itemID] {
			t.Errorf("item %s claimant = %q, want %q", itemID, showRes.Item.Claimant, winnerActor[itemID])
		}
	}

	doc, err := store.Doctor(ctx)
	if err != nil {
		t.Fatalf("store.Doctor: %v", err)
	}
	if !doc.OK {
		t.Errorf("store.Doctor reported OK=false: %+v", doc.Checks)
	}
	if doc.Stats.Posts != soakExpectedPosts {
		t.Errorf("doctor stats.posts = %d, want %d", doc.Stats.Posts, soakExpectedPosts)
	}
}

func TestSoak8ClientsLocalDirect(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	const projectName = "soak-local"
	_, itemIDs := seedSoakProject(t, paths, projectName)

	conn := testConnector(paths)
	sessions := make([]cli.Session, soakWorkers)
	for i := range soakWorkers {
		sess, err := conn.Open(context.Background(), config.ProjectRef{Name: projectName}, false)
		if err != nil {
			t.Fatalf("worker %d Open: %v", i, err)
		}
		if sess.Mode != "direct" {
			_ = sess.Close()
			t.Fatalf("worker %d mode = %q, want direct", i, sess.Mode)
		}
		sessions[i] = sess
	}

	results := make([]soakWorkerResult, soakWorkers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(soakWorkers)
	for i := range soakWorkers {
		go func(w int) {
			defer wg.Done()
			ctx := core.WithIdentity(context.Background(), fmt.Sprintf("client-%d", w))
			results[w] = runSoakWorker(ctx, sessions[w].Executor, w, "local", itemIDs, start)
		}(i)
	}
	close(start)
	wg.Wait()

	for i, sess := range sessions {
		if err := sess.Close(); err != nil {
			t.Errorf("worker %d session Close: %v", i, err)
		}
	}

	assertSoakInvariants(t, paths, projectName, itemIDs, results)
}

func TestSoak8ClientsRemoteServe(t *testing.T) {
	paths := config.Paths{Home: t.TempDir()}
	const projectName = "soak-remote"
	_, itemIDs := seedSoakProject(t, paths, projectName)

	principals := make(map[string]string, soakWorkers)
	tokens := make([]string, soakWorkers)
	for i := range soakWorkers {
		tok := rand.Text()
		tokens[i] = tok
		principals[fmt.Sprintf("client-%d", i)] = tok
	}

	handle, err := testModules().StartServe(context.Background(), ServeOptions{
		Paths:       paths,
		ProjectName: projectName,
		Addr:        "127.0.0.1:0",
		Principals:  principals,
	})
	if err != nil {
		t.Fatalf("StartServe: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = handle.Stop(stopCtx)
	})

	clients := make([]*web.Client, soakWorkers)
	for i := range soakWorkers {
		c, err := web.NewClient(web.ClientConfig{
			Origin:  handle.Origin,
			Token:   tokens[i],
			Project: handle.Project,
		})
		if err != nil {
			t.Fatalf("worker %d web.NewClient: %v", i, err)
		}
		clients[i] = c
	}

	results := make([]soakWorkerResult, soakWorkers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(soakWorkers)
	for i := range soakWorkers {
		go func(w int) {
			defer wg.Done()
			results[w] = runSoakWorker(context.Background(), clients[w], w, "remote", itemIDs, start)
		}(i)
	}
	close(start)
	wg.Wait()

	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := handle.Stop(stopCtx); err != nil {
		t.Fatalf("handle.Stop: %v", err)
	}
	select {
	case <-handle.Done:
	case <-time.After(3 * time.Second):
		t.Fatalf("serve Done channel did not close after Stop")
	}
	assertEndpointGoneAndUnlocked(t, paths, projectName)

	assertSoakInvariants(t, paths, projectName, itemIDs, results)
}

func newMaintTestApp(paths config.Paths, stdin io.Reader) (*cli.App, *bytes.Buffer, *bytes.Buffer) {
	var stdout, stderr bytes.Buffer
	app := cli.NewApp(cli.AppOptions{
		Config:      fileconfig.At(paths),
		Stdin:       stdin,
		Stdout:      &stdout,
		Stderr:      &stderr,
		Connector:   testConnector(paths),
		Lifecycle:   testModules().CLIHandlers(nil),
		Maintenance: MaintenanceHandlers(),
	})
	return app, &stdout, &stderr
}

func mustRunMaintJSON(t *testing.T, paths config.Paths, args ...string) []byte {
	t.Helper()
	app, stdout, stderr := newMaintTestApp(paths, nil)
	code := app.Run(context.Background(), args)
	if code != 0 {
		t.Fatalf("cli %v exited %d; stdout=%s stderr=%s", args, code, stdout.String(), stderr.String())
	}
	return stdout.Bytes()
}

func mustRunMaintResult(t *testing.T, paths config.Paths, args ...string) core.Result {
	t.Helper()
	raw := mustRunMaintJSON(t, paths, args...)
	var res core.Result
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("cli %v invalid JSON: %v\nstdout=%s", args, err, string(raw))
	}
	return res
}

type projectSnapshot struct {
	posts  []core.Post
	items  []core.Item
	tracks []core.Track
	secret string
}

func readProjectSnapshot(t *testing.T, paths config.Paths, projectName string) projectSnapshot {
	t.Helper()
	dbPath, err := paths.ProjectDB(projectName)
	if err != nil {
		t.Fatalf("ProjectDB(%q): %v", projectName, err)
	}
	store, err := sqlite.Open(dbPath, sqlite.OpenOptions{Name: projectName, CreateIfMissing: false})
	if err != nil {
		t.Fatalf("sqlite.Open(%q): %v", projectName, err)
	}
	defer func() {
		_ = store.Close()
	}()

	var snap projectSnapshot
	if err := store.Read(context.Background(), func(rtx core.ReadTx) error {
		meta, err := rtx.Meta()
		if err != nil {
			return err
		}
		snap.secret = meta.CursorSecret

		posts, _, err := rtx.ListPosts(core.PostQuery{IncludeHistory: true, Limit: 200})
		if err != nil {
			return err
		}
		snap.posts = posts

		items, _, err := rtx.ListItems(core.ItemQuery{Limit: 200})
		if err != nil {
			return err
		}
		snap.items = items

		tracks, err := rtx.ListTracks()
		if err != nil {
			return err
		}
		snap.tracks = tracks
		return nil
	}); err != nil {
		t.Fatalf("readProjectSnapshot(%q): %v", projectName, err)
	}
	return snap
}

func TestBackupRestoreExportDoctorEndToEnd(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ESPERANTO_HOME", home)
	paths := config.Paths{Home: home}
	outDir := t.TempDir()

	// Rich Atlas workflow covering post, reply, revise, challenges, ask, claim,
	// respond, implement, verify, resolve, reopen, track set, catchup, ack.
	p1 := mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json",
		"post", "--track", "search", "--kind", core.KindProposal, "--title", "中文短词搜索", "第七回合对空不足与漏怪基线方案")
	if p1.Post == nil || p1.Post.ID != "P0001" {
		t.Fatalf("post P0001 = %+v", p1.Post)
	}

	p2 := mustRunMaintResult(t, paths, "--project", "atlas", "--as", "bob", "--json",
		"reply", "P0001", "--track", "search", "--kind", core.KindNote, "补充中文短词测试集")
	if p2.Post == nil || p2.Post.ID != "P0002" {
		t.Fatalf("reply P0002 = %+v", p2.Post)
	}

	p3 := mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json",
		"revise", "P0001", "--track", "search", "--kind", core.KindProposal, "--title", "中文短词搜索 v2", "第七回合对空不足与漏怪修订方案")
	if p3.Post == nil || p3.Post.ID != "P0003" {
		t.Fatalf("revise P0003 = %+v", p3.Post)
	}

	p4 := mustRunMaintResult(t, paths, "--project", "atlas", "--as", "carol", "--json",
		"reply", "P0003", "--track", "search", "--kind", core.KindReview, "--relation", core.RelChallenges,
		"--challenges", "P0003", "质疑：英文缩写召回率还需验证")
	if p4.Post == nil || p4.Post.ID != "P0004" {
		t.Fatalf("challenges reply P0004 = %+v", p4.Post)
	}

	i1 := mustRunMaintResult(t, paths, "--project", "atlas", "--as", "carol", "--json",
		"ask", "P0003", "--to", "alice", "--track", "search", "请补测英文缩写精度")
	if i1.Item == nil || i1.Item.ID != "I001" {
		t.Fatalf("ask I001 = %+v", i1.Item)
	}
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json", "claim", "I001")
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json",
		"respond", "I001", "--post", "P0004", "--note", "已补充反例")
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json",
		"implement", "I001", "--evidence", "P0004", "--note", "已落地补测")
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "carol", "--json",
		"verify", "I001", "--evidence", "P0004", "--note", "复核通过")
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json",
		"resolve", "I001", "--disposition", core.DispositionAccept, "--note", "同意结案")

	i2 := mustRunMaintResult(t, paths, "--project", "atlas", "--as", "bob", "--json",
		"ask", "P0002", "--to", "alice", "--track", "search", "请复查边缘样本")
	if i2.Item == nil || i2.Item.ID != "I002" {
		t.Fatalf("ask I002 = %+v", i2.Item)
	}
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json", "claim", "I002")
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json",
		"resolve", "I002", "--disposition", core.DispositionDefer, "--note", "暂缓")
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "bob", "--json",
		"reopen", "I002", "--note", "重新开启复查")

	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "alice", "--json",
		"track", "set", "search", "--headline", "搜索基准与精度", "--next", "补齐 10k 压力测试", "--state", "active")

	catchupRes := mustRunMaintResult(t, paths, "--project", "atlas", "--as", "tester", "--json",
		"catchup", "--consumer", "maint-e2e", "--limit", "50")
	if catchupRes.Cursor == "" {
		t.Fatalf("atlas catchup returned empty cursor")
	}
	savedCursor := catchupRes.Cursor
	mustRunMaintResult(t, paths, "--project", "atlas", "--as", "tester", "--json",
		"ack", "--consumer", "maint-e2e", savedCursor)

	// Doctor on atlas.
	docRaw := mustRunMaintJSON(t, paths, "--project", "atlas", "doctor", "--json")
	var docResp struct {
		Report sqlite.DoctorReport `json:"report"`
	}
	if err := json.Unmarshal(docRaw, &docResp); err != nil {
		t.Fatalf("decode atlas doctor JSON: %v\n%s", err, string(docRaw))
	}
	if !docResp.Report.OK {
		t.Fatalf("atlas doctor report.ok = false; checks=%+v", docResp.Report.Checks)
	}

	// Backup atlas.
	backupPath := filepath.Join(outDir, "atlas.bak")
	mustRunMaintJSON(t, paths, "--project", "atlas", "backup", "--out", backupPath, "--json")

	// Export JSONL and Markdown.
	jsonlPath := filepath.Join(outDir, "atlas.jsonl")
	mdPath := filepath.Join(outDir, "atlas.md")
	mustRunMaintJSON(t, paths, "--project", "atlas", "export", "--format", "jsonl", "--out", jsonlPath, "--json")
	mustRunMaintJSON(t, paths, "--project", "atlas", "export", "--format", "markdown", "--out", mdPath, "--json")

	origSnap := readProjectSnapshot(t, paths, "atlas")
	if origSnap.secret == "" {
		t.Fatalf("atlas cursor_secret is empty")
	}
	for _, exportPath := range []string{jsonlPath, mdPath} {
		data, err := os.ReadFile(exportPath)
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", exportPath, err)
		}
		text := string(data)
		if strings.Contains(text, origSnap.secret) {
			t.Fatalf("export %q leaked cursor_secret value", exportPath)
		}
		if strings.Contains(text, "cursor_secret") {
			t.Fatalf("export %q contains cursor_secret key", exportPath)
		}
	}

	// Refuse overwriting existing files/databases.
	for _, args := range [][]string{
		{"--project", "atlas", "backup", "--out", backupPath, "--json"},
		{"--project", "atlas", "export", "--format", "jsonl", "--out", jsonlPath, "--json"},
		{"--project", "atlas", "restore", "--from", backupPath, "--json"},
	} {
		app, _, _ := newMaintTestApp(paths, nil)
		if code := app.Run(context.Background(), args); code == 0 {
			t.Fatalf("overwrite command %v unexpectedly exited 0", args)
		}
	}

	// Restore into clean project atlas-restored.
	restoreRaw := mustRunMaintJSON(t, paths, "--project", "atlas-restored", "restore", "--from", backupPath, "--json")
	var restoreResp struct {
		Report sqlite.RestoreReport `json:"report"`
	}
	if err := json.Unmarshal(restoreRaw, &restoreResp); err != nil {
		t.Fatalf("decode restore JSON: %v\n%s", err, string(restoreRaw))
	}
	if restoreResp.Report.OldGeneration == "" || restoreResp.Report.NewGeneration == "" {
		t.Fatalf("restore generation empty: old=%q new=%q", restoreResp.Report.OldGeneration, restoreResp.Report.NewGeneration)
	}
	if restoreResp.Report.OldGeneration == restoreResp.Report.NewGeneration {
		t.Fatalf("restore did not rotate generation: old=new=%q", restoreResp.Report.NewGeneration)
	}

	restoredSnap := readProjectSnapshot(t, paths, "atlas-restored")
	if restoredSnap.secret == "" || restoredSnap.secret == origSnap.secret {
		t.Fatalf("restore did not rotate cursor_secret")
	}

	// Compare all posts, items, and tracks.
	if len(origSnap.posts) != len(restoredSnap.posts) {
		t.Fatalf("post count mismatch: orig=%d restored=%d", len(origSnap.posts), len(restoredSnap.posts))
	}
	for i := range origSnap.posts {
		op, rp := origSnap.posts[i], restoredSnap.posts[i]
		if op.ID != rp.ID || op.Body != rp.Body || op.SupersededBy != rp.SupersededBy || op.CurrentID != rp.CurrentID {
			t.Fatalf("post %d mismatch:\norig=%+v\nrestored=%+v", i, op, rp)
		}
	}

	if len(origSnap.items) != len(restoredSnap.items) {
		t.Fatalf("item count mismatch: orig=%d restored=%d", len(origSnap.items), len(restoredSnap.items))
	}
	for i := range origSnap.items {
		oi, ri := origSnap.items[i], restoredSnap.items[i]
		if oi.ID != ri.ID ||
			oi.Status != ri.Status ||
			oi.Implemented != ri.Implemented ||
			oi.Verified != ri.Verified ||
			!reflect.DeepEqual(oi.EvidenceIDs, ri.EvidenceIDs) ||
			oi.Disposition != ri.Disposition ||
			oi.Note != ri.Note {
			t.Fatalf("item %d mismatch:\norig=%+v\nrestored=%+v", i, oi, ri)
		}
	}

	if !reflect.DeepEqual(origSnap.tracks, restoredSnap.tracks) {
		t.Fatalf("tracks mismatch:\norig=%+v\nrestored=%+v", origSnap.tracks, restoredSnap.tracks)
	}

	// Old cursor from atlas must be rejected on atlas-restored (exit 2 or 4).
	ackApp, ackOut, ackErr := newMaintTestApp(paths, nil)
	ackCode := ackApp.Run(context.Background(), []string{
		"--project", "atlas-restored", "--as", "tester", "--json",
		"ack", "--consumer", "maint-e2e", savedCursor,
	})
	if ackCode != 2 && ackCode != 4 {
		t.Fatalf("ack with old cursor on atlas-restored exited %d, want 2 or 4; stdout=%s stderr=%s",
			ackCode, ackOut.String(), ackErr.String())
	}

	// Doctor on atlas-restored.
	restoredDocRaw := mustRunMaintJSON(t, paths, "--project", "atlas-restored", "doctor", "--json")
	var restoredDocResp struct {
		Report sqlite.DoctorReport `json:"report"`
	}
	if err := json.Unmarshal(restoredDocRaw, &restoredDocResp); err != nil {
		t.Fatalf("decode atlas-restored doctor JSON: %v\n%s", err, string(restoredDocRaw))
	}
	if !restoredDocResp.Report.OK {
		t.Fatalf("atlas-restored doctor report.ok = false; checks=%+v", restoredDocResp.Report.Checks)
	}
}
