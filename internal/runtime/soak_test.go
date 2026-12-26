package runtime

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/1942ILSX/Esperanto/internal/cli"
	"github.com/1942ILSX/Esperanto/internal/config"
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

	dbPath, err := sqlite.ProjectDB(paths.Home, projectName)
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
