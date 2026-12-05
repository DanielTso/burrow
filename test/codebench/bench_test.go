//go:build codebench

// The /code benchmark: 10 bugs planted in throwaway copies of this repo,
// fixed by the real models on this machine. Run with: make code-bench
// (BUGS=n runs only the first n bugs; BENCH_OUT=path keeps the TSV there;
// BENCH_MODELS=a,b picks models; BENCH_REPEAT=qwen3 runs that model's set again).
package codebench

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"burrow/internal/chat"
	"burrow/internal/code"
	"burrow/internal/dmr"
	"burrow/internal/store"
)

type bug struct {
	name, file, old, new, task, pkg, judge string
}

var bugs = []bug{
	{"shortname", "internal/chat/names.go",
		`if i := strings.LastIndex(ref, "/"); i >= 0 {`, `if i := strings.Index(ref, "/"); i >= 0 {`,
		"ShortName should drop everything up to the last slash", "./internal/chat/", "TestShortNameAndNormalize"},
	{"effort-high", "internal/chat/effort.go",
		"\tcase Off, Low, Med, High:\n", "\tcase Off, Low, Med:\n",
		"ParseEffort rejects high; it should accept off, low, med and high", "./internal/chat/", "TestParseEffort"},
	{"params-m", "internal/chat/caps.go",
		"\tif len(f) > 1 && strings.EqualFold(f[1], \"M\") {\n\t\tv /= 1000\n\t}\n", "",
		"ParseParams should turn \"361.82 M\" into 0.36 billion", "./internal/chat/", "TestCapsSmallM"},
	{"fence-close", "internal/ui/blocks.go",
		"\t\t\t\tinFence = false\n\t\t\t\tdone = append(done, cur.String())\n\t\t\t\tcur.Reset()\n", "\t\t\t\tinFence = false\n",
		"SplitBlocks should end a block at the line that closes a code fence", "./internal/ui/", "TestSplitBlocksFenceKeepsBlankLines"},
	{"progress-zero", "internal/ui/widgets.go",
		"\tif total <= 0 {\n", "\tif total < 0 {\n",
		"ProgressLine must not divide by zero when total is 0", "./internal/ui/", "TestProgressLine"},
	{"slug-cap", "internal/export/markdown.go",
		"\tif len(s) > 50 {\n\t\ts = s[:50]\n\t}\n", "",
		"Slug should cut titles to 50 characters", "./internal/export/", "TestSlug"},
	{"memory-overcap", "internal/memory/memory.go",
		"len(s)/4 > m.MaxTokens", "len(s)/4 < m.MaxTokens",
		"Load should report overCap when the file is bigger than MaxTokens", "./internal/memory/", "TestLoadOverCap"},
	{"burrow-home-db", "internal/config/config.go",
		"\t\t\tDB:          filepath.Join(bh, \"burrow.db\"),\n", "\t\t\tDB:          filepath.Join(home, \".local\", \"share\", \"burrow\", \"burrow.db\"),\n",
		"the DB should live under BURROW_HOME when it is set", "./internal/config/", "TestPathsBurrowHome"},
	{"sameedits-replace", "internal/code/edits.go",
		" || a[i].Search != b[i].Search || a[i].Replace != b[i].Replace {", " || a[i].Search != b[i].Search {",
		"SameEdits should also compare Replace", "./internal/code/", "TestSameEdits"},
	{"sessions-order", "internal/store/store.go",
		"ORDER BY s.updated_at DESC, s.rowid DESC LIMIT ?", "ORDER BY s.updated_at, s.rowid LIMIT ?",
		"Sessions should list the newest session first", "./internal/store/", "TestSessionsNewestFirst"},
}

var defaultModels = []string{"docker.io/ai/qwen3:4b-instruct-2507", "docker.io/ai/granite-4.0-micro:latest"}

func sh(dir string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func repoRoot(t *testing.T) string {
	out, err := sh(".", "git", "rev-parse", "--show-toplevel")
	if err != nil {
		t.Fatal(out, err)
	}
	return strings.TrimSpace(out)
}

// copyRepo copies the tracked files into a fresh temp dir: the real checkout
// is never touched.
func copyRepo(t *testing.T, root string) string {
	out, err := sh(root, "git", "ls-files", "-z")
	if err != nil {
		t.Fatal(out, err)
	}
	dst := t.TempDir()
	for _, f := range strings.Split(strings.TrimRight(out, "\x00"), "\x00") {
		src := filepath.Join(root, f)
		st, err := os.Lstat(src)
		if err != nil || !st.Mode().IsRegular() {
			continue // deleted in the working tree, or not a plain file
		}
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dst, f)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, b, st.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
	}
	return dst
}

func plant(t *testing.T, dir string, b bug) {
	p := filepath.Join(dir, b.file)
	src, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(src), b.old); n != 1 {
		t.Fatalf("%s: the mutation matches %d places in %s (want 1)", b.name, n, b.file)
	}
	if err := os.WriteFile(p, []byte(strings.Replace(string(src), b.old, b.new, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func judge(dir string, b bug) bool {
	_, err := sh(dir, "go", "test", "-count=1", "-run", "^"+b.judge+"$", b.pkg)
	return err == nil
}

// recChat passes requests to the real client and keeps the numbers the
// Result doesn't carry.
type recChat struct {
	cl         chat.Chatter
	completion int
	lastGen    float64
	replies    strings.Builder
}

func (r *recChat) Stream(ctx context.Context, req dmr.ChatRequest, on func(dmr.Delta)) (dmr.Usage, error) {
	fmt.Fprintf(&r.replies, "===== request %d =====\n", strings.Count(r.replies.String(), "===== request")+1)
	u, err := r.cl.Stream(ctx, req, func(d dmr.Delta) { r.replies.WriteString(d.Content); on(d) })
	r.replies.WriteString("\n")
	r.completion += u.CompletionTokens
	if u.GenPerSec > 0 {
		r.lastGen = u.GenPerSec
	}
	return u, err
}

// benchUI says yes to every diff and times the checks.
type benchUI struct {
	mu         sync.Mutex
	checkStart time.Time
	checkTime  time.Duration
	lines      []string
}

func (u *benchUI) mark() {
	if !u.checkStart.IsZero() {
		u.checkTime += time.Since(u.checkStart)
		u.checkStart = time.Time{}
	}
}
func (u *benchUI) Status(l string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.mark()
	if strings.HasPrefix(l, "checking:") {
		u.checkStart = time.Now()
	}
}
func (u *benchUI) Writing() func() { return func() {} }
func (u *benchUI) ConfirmDiff(string) (bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.mark()
	return true, nil
}
func (u *benchUI) Say(l string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.mark()
	u.lines = append(u.lines, l)
}

type row struct {
	order                          int
	model, bug                     string
	success                        bool
	stop                           string
	requests, prompt, cached, comp int
	gen                            float64
	wall, check                    time.Duration
	err                            string
}

func (r row) tsv() string {
	return strings.Join([]string{strconv.Itoa(r.order), chat.ShortName(r.model), r.bug, strconv.FormatBool(r.success),
		r.stop, strconv.Itoa(r.requests), strconv.Itoa(r.prompt), strconv.Itoa(r.cached), strconv.Itoa(r.comp),
		fmt.Sprintf("%.1f", r.gen), fmt.Sprintf("%.1f", r.wall.Seconds()), fmt.Sprintf("%.1f", r.check.Seconds()),
		strings.ReplaceAll(r.err, "\t", " ")}, "\t")
}

const header = "order\tmodel\tbug\tsuccess\tstop\trequests\tprompt_tokens\tcached_tokens\tcompletion_tokens\tgen_tok_s\twall_s\tcheck_s\terror"

func TestCodeBench(t *testing.T) {
	t.Setenv("GOPROXY", "off") // the copies build from the module cache only
	ctx := context.Background()
	root := repoRoot(t)
	for _, c := range [][]string{{"uptime"}, {"nproc"}} {
		out, _ := sh(".", c[0], c[1:]...)
		t.Logf("%s: %s", c[0], strings.TrimSpace(out))
	}
	base, err := dmr.Resolve(ctx, "", dmr.DefaultCandidates)
	if err != nil {
		t.Skip("no Model Runner:", err)
	}
	cl := dmr.New(base)
	local, err := cl.ListModels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := defaultModels
	if v := os.Getenv("BENCH_MODELS"); v != "" {
		want = strings.Split(v, ",")
	}
	type model struct {
		id     string
		window int
	}
	var models []model
	for _, w := range want {
		m, err := chat.Match(local, w)
		if err != nil {
			t.Logf("skipping %s: %v", w, err)
			continue
		}
		win, err := cl.ContextSize(ctx, m.ID) // read only; never configure
		if err != nil || win == 0 {
			win = 8192
		}
		t.Logf("model %s, context %d", m.ID, win)
		models = append(models, model{m.ID, win})
	}
	if len(models) == 0 && os.Getenv("BENCH_JUDGES_ONLY") == "" {
		t.Skip("none of the models are pulled")
	}
	set := bugs
	if n, err := strconv.Atoi(os.Getenv("BUGS")); err == nil && n > 0 && n < len(set) {
		set = set[:n]
	}

	// Every judge must flip, on its own copy, before any model runs.
	for _, b := range set {
		dir := copyRepo(t, root)
		src, _ := os.ReadFile(filepath.Join(dir, b.file))
		if n := chat.EstimateTokens(string(src)); n > 4000 {
			t.Fatalf("%s: %s is ~%d tokens, over /code's limit", b.name, b.file, n)
		}
		if !judge(dir, b) {
			t.Fatalf("%s: judge %s fails before planting", b.name, b.judge)
		}
		plant(t, dir, b)
		if judge(dir, b) {
			t.Fatalf("%s: judge %s still passes after planting", b.name, b.judge)
		}
		t.Logf("judge flips: %s", b.name)
	}

	if os.Getenv("BENCH_JUDGES_ONLY") != "" {
		return
	}
	// Warm-up: load each model so the first timed run doesn't pay for it.
	for _, m := range models {
		start := time.Now()
		_, err := cl.Stream(ctx, dmr.ChatRequest{Model: m.id, MaxTokens: 1, Messages: []dmr.Message{{Role: "user", Content: "hi"}}}, func(dmr.Delta) {})
		t.Logf("warm-up %s: %.1fs (err %v)", chat.ShortName(m.id), time.Since(start).Seconds(), err)
	}

	outPath := os.Getenv("BENCH_OUT")
	if outPath == "" {
		f, err := os.CreateTemp("", "code-bench-*.tsv")
		if err != nil {
			t.Fatal(err)
		}
		outPath = f.Name()
		f.Close()
	}
	out, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	fmt.Fprintln(out, header)
	t.Logf("TSV: %s", outPath)

	order := 0
	runOne := func(m model, b bug) {
		order++
		dir := copyRepo(t, root)
		plant(t, dir, b)
		r := row{order: order, model: m.id, bug: b.name}
		ws, err := code.OpenWorkspace(dir, os.Getenv("HOME"))
		var mem *store.Store
		if err == nil {
			mem, err = store.Open(":memory:")
		}
		if err != nil {
			r.err = "harness: " + err.Error()
		} else {
			rc, ui := &recChat{cl: cl}, &benchUI{}
			runner := &code.Runner{Chat: rc, Model: m.id, Window: m.window, WS: ws, Check: []string{"go", "build", "./..."},
				Journal: mem, UI: ui}
			res, err := runner.Run(ctx, b.task, []string{b.file})
			ws.Close()
			mem.Close()
			if err != nil {
				r.err = err.Error()
			}
			r.stop, r.requests, r.prompt, r.cached = res.Stop, res.Requests, res.PromptTokens, res.CachedTokens
			r.comp, r.gen, r.wall, r.check = rc.completion, rc.lastGen, res.Elapsed, ui.checkTime
			r.success = res.Applied && judge(dir, b)
			os.MkdirAll(outPath+".replies", 0o755)
			os.WriteFile(filepath.Join(outPath+".replies", fmt.Sprintf("%02d-%s-%s.txt", r.order, chat.ShortName(r.model), b.name)), []byte(rc.replies.String()), 0o644)
		}
		fmt.Fprintln(out, r.tsv())
		out.Sync()
		t.Logf("%2d %-24s %-18s ok=%-5v %5.1fs req=%d in=%d cached=%d out=%d %.1ftok/s %s %s", r.order, chat.ShortName(r.model), r.bug,
			r.success, r.wall.Seconds(), r.requests, r.prompt, r.cached, r.comp, r.gen, r.stop, r.err)
	}
	for _, b := range set {
		for _, m := range models { // interleaved, so drift favours neither model
			runOne(m, b)
		}
	}
	if rep := os.Getenv("BENCH_REPEAT"); rep != "" {
		for _, m := range models {
			if strings.Contains(m.id, rep) {
				for _, b := range set {
					runOne(m, b)
				}
			}
		}
	}
}
