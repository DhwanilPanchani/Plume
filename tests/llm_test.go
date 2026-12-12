package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"plume/internal/api"
	"plume/internal/llm"
	"plume/internal/store"
)

// fakeLLM stands in for the paid endpoint: tests never spend money, and `calls` proves whether the guard let a call through.
type fakeLLM struct {
	mu       sync.Mutex
	calls    int
	out      string
	outs     []string // if set: answers in order (the last repeats)
	err      error
	lastUser string
	lastSys  string
	all      [][]llm.Message
}

func (f *fakeLLM) Chat(_ context.Context, msgs []llm.Message) (string, error) {
	sys, user := msgs[0].Content, msgs[1].Content
	time.Sleep(20 * time.Millisecond) // a real call takes time; the estimated cost is duration-based
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastSys, f.lastUser = sys, user
	f.all = append(f.all, msgs)
	if len(f.outs) > 0 {
		i := f.calls - 1
		if i >= len(f.outs) {
			i = len(f.outs) - 1
		}
		return f.outs[i], f.err
	}
	return f.out, f.err
}

func briefingFixture(t *testing.T, e *apiEnv, name string) (tenant string, site int64) {
	t.Helper()
	tenant, site, _ = alertFixture(t, e, name, 12)
	seedForecast(t, e.st, tenant, site, time.Date(2023, 8, 21, 0, 0, 0, 0, time.UTC), 6, 0.9, 0.4)
	return
}

func svc(e *apiEnv, f *fakeLLM, set llm.Settings, t *testing.T) *llm.Service {
	if set.Timeout == 0 {
		set.Timeout = 5 * time.Second
	}
	if set.Model == "" {
		set.Model = "test-model"
	}
	set.CostPerSec = 0.001
	s := &llm.Service{St: e.st, Set: set, Log: t.Logf}
	if f != nil {
		s.LLM = f
	}
	return s
}

func goodOut(site int64) string {
	b, _ := json.Marshal(map[string]any{"components": []any{map[string]any{"type": "ranked-site-list", "lead_h": 6}, map[string]any{"type": "fan-chart", "site_id": site}}})
	return string(b)
}

func TestSpendGuardBlocksCallsPastTheCaps(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	tenant, site := briefingFixture(t, e, "guard-day")
	f := &fakeLLM{out: goodOut(site)}
	s := svc(e, f, llm.Settings{MaxPerDay: 2, MaxTotal: 100, MaxUSD: 100}, t)

	for i := 0; i < 2; i++ {
		if r, err := s.Compose(ctx, tenant, "t", "brief me"); err != nil || r.Status != llm.StatusOK {
			t.Fatalf("call %d: %+v %v", i, r, err)
		}
	}
	r, err := s.Compose(ctx, tenant, "t", "brief me again")
	if err != nil || r.Status != llm.StatusBudget || r.Cap != "daily" || r.Layout != nil {
		t.Fatalf("third call must be blocked by the daily cap: %+v %v", r, err)
	}
	if f.calls != 2 {
		t.Fatalf("the paid endpoint was called %d times; the guard must stop it at 2", f.calls)
	}
	// the counter is persisted: a brand-new service (a restart) sees the same usage and is still blocked
	s2 := svc(e, f, llm.Settings{MaxPerDay: 2, MaxTotal: 100, MaxUSD: 100}, t)
	if r, _ := s2.Compose(ctx, tenant, "t", "after restart"); r.Status != llm.StatusBudget || f.calls != 2 {
		t.Fatalf("cap must survive a restart: %+v calls=%d", r, f.calls)
	}
	u, _ := s2.Usage(ctx, tenant)
	if u.UsedToday != 2 || !u.Exhausted || u.Reason != llm.StatusBudget {
		t.Fatalf("usage: %+v", u)
	}
	// audit: 2 counted ok rows with a cost, blocked rows logged with zero cost and not counted
	calls, _ := e.st.ListLLMCalls(ctx, tenant, 20)
	var ok, blocked int
	for _, c := range calls {
		switch {
		case c.Status == "ok" && c.Counted && c.EstCostUSD > 0 && c.DurationMS != nil:
			ok++
		case c.Status == "blocked_daily" && !c.Counted && c.EstCostUSD == 0:
			blocked++
		default:
			t.Errorf("unexpected audit row %+v", c)
		}
	}
	if ok != 2 || blocked != 2 {
		t.Fatalf("audit rows ok=%d blocked=%d", ok, blocked)
	}
}

func TestSpendGuardTotalAndEstimatedSpendCaps(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	tenant, site := briefingFixture(t, e, "guard-total")
	f := &fakeLLM{out: goodOut(site)}
	s := svc(e, f, llm.Settings{MaxPerDay: 100, MaxTotal: 1, MaxUSD: 100}, t)
	_, _ = s.Compose(ctx, tenant, "t", "one")
	if r, _ := s.Compose(ctx, tenant, "t", "two"); r.Status != llm.StatusBudget || r.Cap != "total" || f.calls != 1 {
		t.Fatalf("total cap: %+v calls=%d", r, f.calls)
	}

	tenant2, site2 := briefingFixture(t, e, "guard-spend")
	f2 := &fakeLLM{out: goodOut(site2)}
	// worst case per call = timeout (5 s) x $0.001 = $0.005; $0.0049 cannot even afford one call
	s3 := svc(e, f2, llm.Settings{MaxPerDay: 100, MaxTotal: 100, MaxUSD: 0.0049}, t)
	if r, _ := s3.Compose(ctx, tenant2, "t", "x"); r.Status != llm.StatusBudget || r.Cap != "spend" || f2.calls != 0 {
		t.Fatalf("spend cap: %+v calls=%d", r, f2.calls)
	}
	// zero means block, never unlimited
	s4 := svc(e, f2, llm.Settings{MaxPerDay: 0, MaxTotal: 100, MaxUSD: 100}, t)
	if r, _ := s4.Compose(ctx, tenant2, "t", "x"); r.Status != llm.StatusBudget || f2.calls != 0 {
		t.Fatalf("zero cap must block: %+v", r)
	}
}

func TestSpendGuardConcurrentCallsCannotOvershoot(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	tenant, site := briefingFixture(t, e, "guard-race")
	f := &fakeLLM{out: goodOut(site)}
	s := svc(e, f, llm.Settings{MaxPerDay: 3, MaxTotal: 100, MaxUSD: 100}, t)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = s.Compose(ctx, tenant, "t", "race") }()
	}
	wg.Wait()
	if f.calls != 3 {
		t.Fatalf("12 concurrent requests, cap 3: endpoint called %d times", f.calls)
	}
}

func TestKillSwitchNeverCallsTheEndpoint(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	tenant, site := briefingFixture(t, e, "killswitch")
	f := &fakeLLM{out: goodOut(site)}
	s := svc(e, f, llm.Settings{Disabled: true, MaxPerDay: 100, MaxTotal: 100, MaxUSD: 100}, t)
	r, err := s.Compose(ctx, tenant, "t", "brief me")
	if err != nil || r.Status != llm.StatusDisabled || r.Layout != nil || f.calls != 0 {
		t.Fatalf("kill switch: %+v %v calls=%d", r, err, f.calls)
	}
	if u, _ := s.Usage(ctx, tenant); u.Enabled || u.Reason != llm.StatusDisabled || u.UsedToday != 0 {
		t.Fatalf("usage: %+v", u)
	}
	calls, _ := e.st.ListLLMCalls(ctx, tenant, 5)
	if len(calls) != 1 || calls[0].Status != "blocked_disabled" || calls[0].Counted {
		t.Fatalf("the kill-switch hit must be logged and not counted: %+v", calls)
	}
}

func TestInvalidLLMOutputFallsBackAndIsLogged(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	tenant, site := briefingFixture(t, e, "invalid")
	for name, out := range map[string]string{
		"prose with a made-up number": "Smoke will hit 120 ug/m3 at Yreka tomorrow.",
		"invented site id":            `{"components":[{"type":"fan-chart","site_id":987654}]}`,
		"smuggled text field":         `{"components":[{"type":"fan-chart","site_id":` + itoa(site) + `,"note":"PM2.5 80"}]}`,
		"empty":                       "",
	} {
		f := &fakeLLM{out: out}
		s := svc(e, f, llm.Settings{MaxPerDay: 100, MaxTotal: 100, MaxUSD: 100}, t)
		r, err := s.Compose(ctx, tenant, "t", "brief me")
		if err != nil || r.Status != llm.StatusInvalid || r.Layout != nil {
			t.Fatalf("%s: want fallback, got %+v %v", name, r, err)
		}
		if strings.Contains(r.Reason, "120") || strings.Contains(r.Reason, "PM2.5") {
			t.Fatalf("%s: model text leaked into the response: %q", name, r.Reason)
		}
	}
	calls, _ := e.st.ListLLMCalls(ctx, tenant, 20)
	if len(calls) != 8 { // each invalid answer is retried exactly once, and both attempts are audited
		t.Fatalf("want 8 audit rows (4 x 2 attempts), got %d", len(calls))
	}
	for _, c := range calls {
		if c.Status != "invalid_output" || !c.Counted || c.Error == nil {
			t.Fatalf("failure must be logged with its reason and still count against the cap: %+v", c)
		}
	}
	// an upstream failure is also a clean state, logged, and costs against the cap (cold starts are billed)
	fe := &fakeLLM{err: io.ErrUnexpectedEOF}
	r, _ := svc(e, fe, llm.Settings{MaxPerDay: 100, MaxTotal: 100, MaxUSD: 100}, t).Compose(ctx, tenant, "t", "x")
	if r.Status != llm.StatusUpstream || r.Layout != nil {
		t.Fatalf("upstream: %+v", r)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestPromptHasNoNumbersToCopyAndRulesForbidThem(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	tenant, site := briefingFixture(t, e, "prompt")
	f := &fakeLLM{out: goodOut(site)}
	s := svc(e, f, llm.Settings{MaxPerDay: 10, MaxTotal: 10, MaxUSD: 10}, t)
	if r, err := s.Compose(ctx, tenant, "t", "brief me on tomorrow's sites"); err != nil || r.Status != llm.StatusOK {
		t.Fatalf("%+v %v", r, err)
	}
	for _, bad := range []string{"0.9", "0.4", "35.5", "exceedance", "prob"} {
		if strings.Contains(f.lastUser, bad) {
			t.Errorf("context handed to the model contains %q: %s", bad, f.lastUser)
		}
	}
	if !strings.Contains(f.lastUser, `"6":"severe"`) && !strings.Contains(f.lastUser, `"6":"high"`) {
		t.Errorf("expected a qualitative band for lead 6: %s", f.lastUser)
	}
	if !strings.Contains(f.lastSys, "Never output any measurement") || !strings.Contains(f.lastSys, `"type":"fan-chart"`) {
		t.Error("system prompt must forbid numbers and carry the catalog")
	}
}

func TestBriefingEndpointStatesAndValidation(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	tenant, site := briefingFixture(t, e, "http-briefing")
	_, key := e.key(t, "http-briefing")
	f := &fakeLLM{out: goodOut(site)}
	srv := httptest.NewServer((&api.Server{St: e.st, Briefing: svc(e, f, llm.Settings{MaxPerDay: 1, MaxTotal: 10, MaxUSD: 10}, t), Log: t.Logf}).Handler())
	defer srv.Close()
	post := func(body string) (int, map[string]any) {
		req, _ := http.NewRequest("POST", srv.URL+"/v1/briefing", bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&m)
		return resp.StatusCode, m
	}
	if c, _ := post(`{"request":""}`); c != 400 {
		t.Fatalf("empty request: %d", c)
	}
	if c, _ := post(`{"request":"` + strings.Repeat("x", 500) + `"}`); c != 400 {
		t.Fatalf("overlong request: %d", c)
	}
	if f.calls != 0 {
		t.Fatal("rejected requests must not reach the model")
	}
	c, m := post(`{"request":"brief me"}`)
	if c != 200 || m["status"] != "ok" || m["layout"] == nil {
		t.Fatalf("ok path: %d %v", c, m)
	}
	if c, m = post(`{"request":"again"}`); c != 200 || m["status"] != "budget_exhausted" || m["cap"] != "daily" || m["layout"] != nil {
		t.Fatalf("exhausted path: %d %v", c, m)
	}
	// unauthenticated and cross-tenant
	resp, _ := http.Post(srv.URL+"/v1/briefing", "application/json", strings.NewReader(`{"request":"x"}`))
	if resp.StatusCode != 401 {
		t.Fatalf("no key: %d", resp.StatusCode)
	}
	other := tenantID(t, e.cfg, "someone-else-b")
	if cs, _ := e.st.ListLLMCalls(ctx, other, 10); len(cs) != 0 {
		t.Fatalf("another tenant must not see these audit rows: %v", cs)
	}
	_ = tenant
	req, _ := http.NewRequest("GET", srv.URL+"/v1/briefing/status", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	r2, _ := http.DefaultClient.Do(req)
	var st map[string]any
	_ = json.NewDecoder(r2.Body).Decode(&st)
	if st["used_today"] != float64(1) || st["exhausted"] != true {
		t.Fatalf("status: %v", st)
	}
}

func TestRunPodClientProtocolAndKeyHygiene(t *testing.T) {
	var gotAuth, gotPath string
	var gotBody map[string]any
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		if gotBody["model"] == "fail" {
			http.Error(w, "secret-ish upstream body", 500)
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"components\":[]}"}}]}`))
	}))
	defer fake.Close()
	c := &llm.Client{BaseURL: fake.URL + "/v2/abc/openai/v1", APIKey: "rpa_SECRET", Model: "m", HTTP: fake.Client()}
	out, err := c.Chat(context.Background(), []llm.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "usr"}})
	if err != nil || out != `{"components":[]}` || gotAuth != "Bearer rpa_SECRET" || gotPath != "/v2/abc/openai/v1/chat/completions" {
		t.Fatalf("out=%q err=%v auth-ok=%v path=%s", out, err, gotAuth == "Bearer rpa_SECRET", gotPath)
	}
	if gotBody["temperature"] != float64(0) {
		t.Errorf("request body: %v", gotBody)
	}
	c.Model = "fail"
	if _, err := c.Chat(context.Background(), []llm.Message{{Role: "system", Content: "s"}, {Role: "user", Content: "u"}}); err == nil || strings.Contains(err.Error(), "secret-ish") || strings.Contains(err.Error(), "rpa_SECRET") {
		t.Fatalf("error must not echo the upstream body or key: %v", err)
	}
	c.BaseURL = "http://127.0.0.1:1/v2/abc/openai/v1" // connection error text must not carry the key
	if _, err := c.Chat(context.Background(), []llm.Message{{Role: "system", Content: "s"}, {Role: "user", Content: "u"}}); err == nil || strings.Contains(err.Error(), "rpa_SECRET") {
		t.Fatalf("connection error: %v", err)
	}
	if _, err := llm.NewRunPod("../evil", "k", "m", time.Second); err == nil {
		t.Fatal("endpoint id must be validated: the API key may only ever go to api.runpod.ai")
	}
}

var _ = store.ErrNotFound

func TestInvalidOutputIsRetriedOnceWithTheValidationErrorFedBack(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	tenant, site := briefingFixture(t, e, "retry-ok")
	bad := `{"components":[{"type":"fan-chart","site_id":` + itoa(site) + `,"lead_h":6}]}` // the real Qwen mistake: lead_h on fan-chart
	f := &fakeLLM{outs: []string{bad, goodOut(site)}}
	s := svc(e, f, llm.Settings{MaxPerDay: 10, MaxTotal: 10, MaxUSD: 10}, t)
	r, err := s.Compose(ctx, tenant, "t", "brief me")
	if err != nil || r.Status != llm.StatusOK || r.Layout == nil || f.calls != 2 {
		t.Fatalf("want ok after one retry: %+v %v calls=%d", r, err, f.calls)
	}
	second := f.all[1]
	if len(second) != 4 || second[2].Role != "assistant" || second[2].Content != bad || !strings.Contains(second[3].Content, `field "lead_h" not allowed`) {
		t.Fatalf("retry must carry the rejected answer and the validator's message: %+v", second)
	}
	calls, _ := e.st.ListLLMCalls(ctx, tenant, 10)
	if len(calls) != 2 || calls[0].Status != "ok" || calls[1].Status != "invalid_output" || !calls[0].Counted || !calls[1].Counted {
		t.Fatalf("both attempts must be audited and counted: %+v", calls)
	}
	if u, _ := s.Usage(ctx, tenant); u.UsedToday != 2 {
		t.Fatalf("the retry costs against the cap: %+v", u)
	}
}

func TestRetryIsCappedAndRespectsTheSpendGuard(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	tenant, site := briefingFixture(t, e, "retry-cap")
	bad := `{"components":[{"type":"fan-chart","site_id":` + itoa(site) + `,"x":1}]}`
	f := &fakeLLM{out: bad}
	r, _ := svc(e, f, llm.Settings{MaxPerDay: 10, MaxTotal: 10, MaxUSD: 10}, t).Compose(ctx, tenant, "t", "brief me")
	if r.Status != llm.StatusInvalid || r.Layout != nil || f.calls != 2 {
		t.Fatalf("two invalid answers => fallback after exactly 2 calls: %+v calls=%d", r, f.calls)
	}
	// a cap of 1: the retry is blocked by the guard, so only one paid call happens and the user gets the fallback
	e = newAPIEnv(t) // caps are account-wide, so use a fresh database for the second scenario
	tenant2, site2 := briefingFixture(t, e, "retry-guard")
	f2 := &fakeLLM{out: `{"components":[{"type":"fan-chart","site_id":` + itoa(site2) + `,"x":1}]}`}
	r2, _ := svc(e, f2, llm.Settings{MaxPerDay: 1, MaxTotal: 10, MaxUSD: 10}, t).Compose(ctx, tenant2, "t", "brief me")
	if r2.Status != llm.StatusInvalid || f2.calls != 1 {
		t.Fatalf("retry must not bypass the cap: %+v calls=%d", r2, f2.calls)
	}
}
