package mcp_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kooper8/kooper8-cli/internal/client"
	"github.com/kooper8/kooper8-cli/internal/mcp"
)

// fakeAPI records requests and answers a few routes.
type fakeAPI struct {
	mu    sync.Mutex
	calls []string
	polls int
	// clients are the X-Kooper8-Client headers of non-GET requests.
	clients []string
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.RequestURI())
	if r.Method != http.MethodGet {
		f.clients = append(f.clients, r.Header.Get("X-Kooper8-Client"))
	}
	f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer op8p_test" {
		w.WriteHeader(401)
		_, _ = io.WriteString(w, `{"error":"invalid or deleted API token"}`)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.URL.Path {
	case "GET /clusters":
		_, _ = io.WriteString(w, `[{"id":"c1"}]`)
	case "GET /clusters/c1/resources/Pod":
		_, _ = io.WriteString(w, `[{"namespace":"shop","name":"web-1"},{"namespace":"kube-system","name":"dns"}]`)
	case "POST /clusters/c1/investigations":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["question"] != "why?" {
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, `{"id":"inv1","state":"running"}`)
	case "GET /investigations/inv1":
		f.mu.Lock()
		f.polls++
		n := f.polls
		f.mu.Unlock()
		state := "running"
		if n >= 2 {
			state = "done"
		}
		_, _ = io.WriteString(w, `{"id":"inv1","state":"`+state+`","steps":[{"secret":"transcript"}],"report":{"summary":"OOM"}}`)
	case "POST /clusters/c1/plans":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		b, _ := json.Marshal(map[string]any{"id": "p1", "state": "proposed", "params": body["params"], "autoRollback": body["autoRollback"]})
		_, _ = w.Write(b)
	case "GET /plans/inv1", "GET /plans/ok":
		_, _ = io.WriteString(w, `{"id":"ok","state":"approved","approvals":[{"by":{"name":"admin@example.com"}}]}`)
	case "GET /plans/waiting":
		_, _ = io.WriteString(w, `{"id":"waiting","state":"preflighted","requiredApprovals":1,"approvals":[]}`)
	case "GET /plans/noapproval":
		// Approved with no approval on record: not something a person approved.
		_, _ = io.WriteString(w, `{"id":"noapproval","state":"approved","approvals":[]}`)
	case "GET /plans/mine":
		_, _ = io.WriteString(w, `{"id":"mine","state":"preflighted","requiredApprovals":0,"approvals":[]}`)
	case "POST /plans/inv1/execute", "POST /plans/ok/execute":
		_, _ = io.WriteString(w, `{"id":"ok","state":"verifying"}`)
	case "POST /clusters/c1/logs":
		w.WriteHeader(403)
		_, _ = io.WriteString(w, `{"error":"the read-logs tier is off"}`)
	default:
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"error":"not found"}`)
	}
}

type session struct {
	t   *testing.T
	in  *io.PipeWriter
	out *bufio.Scanner
	n   int
}

func start(t *testing.T, token string) (*session, *fakeAPI) {
	t.Helper()
	f := &fakeAPI{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return startAt(t, srv.URL, token), f
}

// startAt serves MCP against the API at url.
func startAt(t *testing.T, url, token string) *session {
	t.Helper()
	api, err := client.New(client.Config{URL: url, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = mcp.Serve(ctx, api, inR, outW)
		_ = outW.Close()
	}()
	t.Cleanup(func() { _ = inW.Close(); cancel(); <-done })
	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	return &session{t: t, in: inW, out: sc}
}

func (s *session) send(raw string) {
	s.t.Helper()
	if _, err := io.WriteString(s.in, raw+"\n"); err != nil {
		s.t.Fatal(err)
	}
}

func (s *session) read() map[string]any {
	s.t.Helper()
	if !s.out.Scan() {
		s.t.Fatal("no response")
	}
	var m map[string]any
	if err := json.Unmarshal(s.out.Bytes(), &m); err != nil {
		s.t.Fatalf("response %q: %v", s.out.Text(), err)
	}
	return m
}

func (s *session) call(method string, params any) map[string]any {
	s.t.Helper()
	s.n++
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": s.n, "method": method, "params": params})
	s.send(string(b))
	return s.read()
}

func (s *session) tool(name string, args any) (string, bool) {
	s.t.Helper()
	r := s.call("tools/call", map[string]any{"name": name, "arguments": args})
	res, ok := r["result"].(map[string]any)
	if !ok {
		s.t.Fatalf("%s: %v", name, r)
	}
	isErr, _ := res["isError"].(bool)
	return res["content"].([]any)[0].(map[string]any)["text"].(string), isErr
}

func TestMCP(t *testing.T) {
	mcp.InvestigationWait = 20 * time.Second
	s, f := start(t, "op8p_test")

	init := s.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "t"}})
	res := init["result"].(map[string]any)
	if res["protocolVersion"] != "2025-06-18" || res["capabilities"].(map[string]any)["tools"] == nil {
		t.Fatalf("initialize: %v", init)
	}
	s.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`) // no answer
	if r := s.call("initialize", map[string]any{"protocolVersion": "1999-01-01"}); r["result"].(map[string]any)["protocolVersion"] != "2025-11-25" {
		t.Fatalf("unknown version: %v", r)
	}

	list := s.call("tools/list", map[string]any{})["result"].(map[string]any)["tools"].([]any)
	names := map[string]bool{}
	for _, x := range list {
		m := x.(map[string]any)
		names[m["name"].(string)] = true
		if m["inputSchema"].(map[string]any)["type"] != "object" {
			t.Fatalf("schema of %v", m["name"])
		}
	}
	for _, n := range []string{"list_clusters", "list_resources", "list_managed", "upgrade_readiness", "security_posture", "who_can", "search_objects", "fleet_overview", "rightsizing", "hygiene_checks", "search_runbook", "vulnerabilities", "read_logs", "investigate", "propose_change", "get_plan", "search_charts", "show_chart", "propose_helm_install", "propose_helm_upgrade", "execute_plan"} {
		if !names[n] {
			t.Fatalf("missing tool %s in %v", n, names)
		}
	}
	for n := range names {
		if strings.Contains(n, "approve") || strings.Contains(n, "reject") || strings.Contains(n, "revert") ||
			strings.Contains(n, "execute") && n != "execute_plan" {
			t.Fatalf("an MCP client must not approve, reject or revert, and runs plans only with execute_plan: %s", n)
		}
	}

	if text, isErr := s.tool("list_clusters", nil); isErr || text != `[{"id":"c1"}]` {
		t.Fatalf("list_clusters: %q %v", text, isErr)
	}
	if text, _ := s.tool("list_resources", map[string]any{"cluster": "c1", "kind": "Pod", "namespace": "shop"}); strings.Contains(text, "dns") || !strings.Contains(text, "web-1") {
		t.Fatalf("namespace filter: %s", text)
	}
	if text, isErr := s.tool("list_resources", map[string]any{"cluster": "c1"}); !isErr || !strings.Contains(text, "kind is required") {
		t.Fatalf("missing argument: %q %v", text, isErr)
	}
	// An API refusal is a tool error the model can read.
	if text, isErr := s.tool("read_logs", map[string]any{"cluster": "c1", "namespace": "shop", "pod": "web-1"}); !isErr || !strings.Contains(text, "read-logs tier is off") || !strings.Contains(text, "403") {
		t.Fatalf("refused: %q %v", text, isErr)
	}
	// investigate waits for the report and leaves the model's transcript out.
	text, isErr := s.tool("investigate", map[string]any{"cluster": "c1", "question": "why?"})
	if isErr || !strings.Contains(text, `"state":"done"`) || !strings.Contains(text, "OOM") || strings.Contains(text, "transcript") {
		t.Fatalf("investigate: %q", text)
	}
	text, isErr = s.tool("propose_change", map[string]any{"cluster": "c1", "action": "scale_deployment", "namespace": "shop",
		"name": "web", "reason": "load", "params": map[string]any{"replicas": 3}, "auto_rollback": true})
	if isErr || !strings.Contains(text, `"replicas":"3"`) || !strings.Contains(text, `"autoRollback":true`) || !strings.Contains(text, "Once a person approves it") {
		t.Fatalf("propose: %q", text)
	}
	if text, isErr := s.tool("propose_change", map[string]any{"cluster": "c1", "action": "debug_pod", "namespace": "shop", "name": "web-1", "reason": "r"}); !isErr || !strings.Contains(text, "kooper8 debug") {
		t.Fatalf("debug_pod through MCP: %v %q", isErr, text)
	}
	if _, isErr := s.tool("propose_change", map[string]any{"cluster": "c1", "action": "scale_deployment", "name": "web"}); !isErr {
		t.Fatal("a proposal without a reason")
	}

	if r := s.call("tools/call", map[string]any{"name": "approve_plan", "arguments": map[string]any{}}); r["error"] == nil {
		t.Fatalf("unknown tool: %v", r)
	}
	if r := s.call("resources/list", nil); r["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Fatalf("unknown method: %v", r)
	}
	s.send(`{not json`)
	if r := s.read(); r["error"].(map[string]any)["code"].(float64) != -32700 {
		t.Fatalf("parse error: %v", r)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if strings.Contains(c, "/approve") || strings.Contains(c, "/execute") {
			t.Fatalf("called %s", c)
		}
	}
}

func TestMCPBadToken(t *testing.T) {
	s, _ := start(t, "op8p_wrong")
	s.call("initialize", map[string]any{"protocolVersion": "2025-06-18"})
	if text, isErr := s.tool("list_clusters", nil); !isErr || !strings.Contains(text, "401") {
		t.Fatalf("bad token: %q %v", text, isErr)
	}
}

// A client that sends a call right after initialize, without waiting for
// the answer (as a script does), still has its name on that call: the
// audit log records which client proposed a plan.
func TestInitializeBeforeTheNextCall(t *testing.T) {
	for i := 0; i < 50; i++ {
		f := &fakeAPI{}
		srv := httptest.NewServer(f)
		api, err := client.New(client.Config{URL: srv.URL, Token: "op8p_test"})
		if err != nil {
			t.Fatal(err)
		}
		in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"script","version":"1"}}}` + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"investigate","arguments":{"cluster":"c1","question":"why?"}}}` + "\n"
		mcp.InvestigationWait = time.Millisecond
		if err := mcp.Serve(context.Background(), api, strings.NewReader(in), io.Discard); err != nil {
			t.Fatal(err)
		}
		srv.Close()
		f.mu.Lock()
		clients := slices.Clone(f.clients)
		f.mu.Unlock()
		if len(clients) == 0 || clients[0] != "script/1" {
			t.Fatalf("run %d: the call after initialize sent X-Kooper8-Client %q", i, clients)
		}
	}
}

// execute_plan runs only a plan a person approved: one waiting for its
// approval, one that needs none (a person's own token may run those, MCP
// may not) and one with no approval on record are refused before any
// request that changes something.
func TestExecutePlanOnlyApproved(t *testing.T) {
	s, f := start(t, "op8p_test")
	s.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "clientInfo": map[string]any{"name": "t", "version": "1"}})
	for _, id := range []string{"waiting", "mine", "noapproval", "missing"} {
		f.mu.Lock()
		before := len(f.calls)
		f.mu.Unlock()
		text, isErr := s.tool("execute_plan", map[string]any{"id": id})
		if !isErr {
			t.Errorf("plan %s ran: %s", id, text)
		}
		f.mu.Lock()
		for _, c := range f.calls[before:] {
			if !strings.HasPrefix(c, "GET ") {
				t.Errorf("plan %s: %s", id, c)
			}
		}
		f.mu.Unlock()
	}
	text, isErr := s.tool("execute_plan", map[string]any{"id": "ok"})
	if isErr || !strings.Contains(text, "verifying") || !strings.Contains(text, "get_plan") {
		t.Fatalf("approved plan: %v %s", isErr, text)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if last := f.calls[len(f.calls)-1]; last != "POST /plans/ok/execute" {
		t.Fatalf("last call %s", last)
	}
}
