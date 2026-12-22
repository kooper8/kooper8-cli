package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"github.com/kooper8/kooper8-cli/internal/auditchain"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kooper8/kooper8-cli/internal/client"
)

type fake struct {
	mu     sync.Mutex
	bodies map[string]map[string]any
	audit  []auditchain.Record // ascending
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") == "Bearer ko8g_good" && r.URL.Path == "/me" {
		_, _ = io.WriteString(w, `{"email":"ana@example.com","tenant":"default","role":"operator",
			"agent":{"id":"agt_1","name":"sre-agent","ownerEmail":"ana@example.com"}}`)
		return
	}
	if r.Header.Get("Authorization") != "Bearer ko8p_good" {
		w.WriteHeader(401)
		_, _ = io.WriteString(w, `{"error":"invalid or deleted API token"}`)
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	f.bodies[r.Method+" "+r.URL.Path] = body
	f.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /audit":
		// Newest first, below ?before, at most ?limit (as the control plane).
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		page := []auditchain.Record{}
		for i := len(f.audit) - 1; i >= 0 && len(page) < limit; i-- {
			if before == 0 || f.audit[i].Seq < before {
				page = append(page, f.audit[i])
			}
		}
		_ = json.NewEncoder(w).Encode(page)
	case "GET /audit/verify":
		_, _ = fmt.Fprintf(w, `{"ok":true,"entries":%d}`, len(f.audit))
	case "GET /me":
		_, _ = io.WriteString(w, `{"email":"ana@example.com","tenant":"default","role":"operator"}`)
	case "GET /clusters/c1/resources/Pod":
		_, _ = io.WriteString(w, `[{"namespace":"shop","name":"web-1","phase":"Running","containers":[{"ready":true,"restartCount":4}]},{"namespace":"other","name":"x","phase":"Pending"}]`)
	case "GET /access/requests":
		_, _ = io.WriteString(w, `[{"id":"ar_1","email":"carol@example.com","role":"operator","baseRole":"viewer","effective":"approved","duration":"1h0m0s",
			"reason":"INC-42","decidedBy":"admin@example.com","expires":"2026-12-04T11:00:00Z"}]`)
	case "POST /access/requests":
		w.WriteHeader(201)
		_, _ = io.WriteString(w, `{"id":"ar_2","role":"operator","duration":"30m0s","effective":"pending"}`)
	case "POST /access/requests/ar_2/approve":
		_, _ = io.WriteString(w, `{"id":"ar_2","email":"carol@example.com","role":"operator","baseRole":"viewer","effective":"approved","duration":"30m0s","reason":"r"}`)
	case "GET /fleet/vulnerabilities":
		if r.URL.Query().Get("minSeverity") != "critical" {
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, `{"clusters":[{"id":"c1","scanner":true,"reports":1},{"id":"c2","scanner":false,"reason":"install Trivy Operator"}],
			"totals":{"images":2,"scanned":1,"unscanned":1,"fixable":1,"affectedWorkloads":1,"cves":{"critical":1}},
			"images":[{"image":"nginx:1.25","scanned":true,"counts":{"critical":1},"fixable":1,"workloads":[{"cluster":"c1","kind":"Deployment","namespace":"shop","name":"web"}]}],
			"cves":[{"id":"CVE-2024-0001","severity":"CRITICAL","fixable":true,"packages":[{"name":"libssl3","installed":"3.0.11","fixed":"3.0.13"}],"workloadCount":1,
			"workloads":[{"cluster":"c1","kind":"Deployment","namespace":"shop","name":"web","container":"app"}],"clusters":["c1"]}]}`)
	case "GET /runbook":
		if r.URL.Query().Get("q") != "web crash" {
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, `[{"investigationId":"inv_1","clusterId":"c1","verdict":"confirmed","recordedBy":"ana","question":"why?","rootCause":"no DB host",
			"investigatedAt":"2026-12-01T00:00:00Z","focus":{"kind":"Pod","namespace":"shop","name":"web-1"},
			"fix":{"planId":"pl_1","action":"set_env","kind":"Deployment","namespace":"shop","name":"web","state":"done","verified":true},"score":3.5,"why":["same workload"]}]`)
	case "PUT /investigations/inv_1/outcome":
		_, _ = io.WriteString(w, `{}`)
	case "GET /hygiene/checks":
		_, _ = io.WriteString(w, `[{"id":"hc_1","name":"failed pods","type":"search","query":"phase:Failed","cluster":"*","every":"24h0m0s","slack":true,
			"last":{"at":"2026-12-04T10:00:00Z","total":3,"clusters":2,"new":[{"cluster":"c1","severity":"info","title":"Pod a/b"}],"resolved":[]}}]`)
	case "POST /hygiene/checks":
		w.WriteHeader(201)
		_, _ = io.WriteString(w, `{"id":"hc_2","name":"posture"}`)
	case "POST /hygiene/checks/hc_1/run":
		_, _ = io.WriteString(w, `{"at":"2026-12-04T10:00:00Z","total":1,"clusters":1,"items":[{"cluster":"c1","severity":"info","title":"Pod a/c"}],
			"new":[{"cluster":"c1","severity":"info","title":"Pod a/c"}],"resolved":[{"cluster":"c1","severity":"info","title":"Pod a/b"}],"errors":{"c2":"not connected"}}`)
	case "DELETE /hygiene/checks/hc_1":
		w.WriteHeader(204)
	case "GET /clusters/c1/rightsizing":
		if r.URL.Query().Get("minHours") != "0" {
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, `{"totals":{"requestedCpuMilli":2000,"recommendedCpuMilli":240},"workloads":[{"namespace":"shop","kind":"Deployment","name":"web","verdict":"over","pods":2,"current":{"cpuRequestMilli":1000,"memRequestBytes":1073741824},"recommended":{"cpuRequestMilli":120,"memRequestBytes":134217728},"observed":{"hours":30,"cpuTypicalMilli":100,"memPeakBytes":104857600}}]}`)
	case "GET /search":
		if r.URL.Query().Get("q") != `kind:Pod "name:a b"` {
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"error":"bad query `+r.URL.Query().Get("q")+`"}`)
			return
		}
		_, _ = io.WriteString(w, `{"total":3,"clusters":2,"truncated":true,"hits":[{"cluster":"c1","kind":"Pod","namespace":"shop","name":"a b"}],"errors":{"c2":"not connected"}}`)
	case "GET /fleet/overview":
		_, _ = io.WriteString(w, `[{"id":"c1","kubeVersion":"v1.37.0","nodes":3,"nodesReady":2,"pods":10,"podsUnhealthy":1,"posture":{"critical":1},"rbacCollected":true}]`)
	case "GET /clusters/c1/posture":
		_, _ = io.WriteString(w, `{"findings":[{"severity":"high","check":"rbac-secrets","title":"1 subject(s) can read Secrets cluster-wide","objects":[{"kind":"ServiceAccount","namespace":"build","name":"ci","note":"ClusterRoleBinding ci → ClusterRole secret-reader, cluster-wide"}]}],"namespaces":[{"name":"shop","workloads":2,"failBaseline":1,"failRestricted":2,"suggested":"privileged"}],"counts":{"high":1}}`)
	case "GET /clusters/c1/rbac/who-can":
		if r.URL.Query().Get("namespace") != "shop" || r.URL.Query().Get("resource") != "pods/exec" {
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, `{"grants":[{"subject":{"kind":"Group","name":"oncall"},"namespace":"shop","bindingKind":"RoleBinding","binding":"shop/debuggers","roleKind":"ClusterRole","role":"debugger"}]}`)
	case "GET /clusters/c1/upgrade":
		if r.URL.Query().Get("target") != "1.32" {
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, `{"current":"1.31","target":"1.32","ready":false,"findings":[{"severity":"blocker","check":"disruption-budgets","title":"1 disruption budget(s) allow no disruption","objects":[{"kind":"PodDisruptionBudget","namespace":"shop","name":"db"}]}],"unchecked":["deprecated API requests: forbidden"]}`)
	case "GET /clusters/c1/managed":
		_, _ = io.WriteString(w, `{"releases":true,"groups":[{"tool":"argocd","kind":"Application","name":"shop-api","objects":[{"kind":"Deployment","namespace":"shop","name":"api"}]},{"tool":"helm","kind":"Release","namespace":"shop","name":"web","chart":"web-1.2.0","objects":[],"revisions":[{"revision":7,"status":"deployed"}]}]}`)
	case "GET /plans/p1":
		_, _ = io.WriteString(w, `{"id":"p1","clusterId":"c1","state":"proposed","action":"scale_deployment","kind":"Deployment","namespace":"shop","name":"web","hash":"h-123","requiredApprovals":1,"preflight":{"risk":{"level":"low"},"blast":{"pods":2}}}`)
	case "GET /plans/p2":
		_, _ = io.WriteString(w, `{"id":"p2","clusterId":"c1","state":"preflighted","action":"rollout_undo","namespace":"shop","name":"web",
			"reason":"bad image tag","proposedBy":{"name":"agent:sre-agent (agt_1)"},
			"agent":{"id":"agt_1","name":"sre-agent","ownerEmail":"ana@example.com","client":"claude-code/2.1"}}`)
	case "POST /plans/p1/approve", "POST /plans/p1/execute":
		_, _ = io.WriteString(w, `{"id":"p1","state":"approved"}`)
	case "POST /clusters/c1/plans":
		_, _ = io.WriteString(w, `{"id":"p2","clusterId":"c1","state":"proposed","action":"scale_deployment","kind":"Deployment","namespace":"shop","name":"web"}`)
	default:
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"error":"not found"}`)
	}
}

func setup(t *testing.T) (*fake, string) {
	t.Helper()
	f := &fake{bodies: map[string]map[string]any{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home+"/.config")
	t.Setenv("KOOPER8_CONFIG", "")
	t.Setenv("KOOPER8_URL", "")
	t.Setenv("KOOPER8_TOKEN", "")
	t.Setenv("KOOPER8_TENANT", "")
	return f, srv.URL
}

func kooper8(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	err := run(context.Background(), args, strings.NewReader(stdin), &out)
	return out.String(), err
}

func TestLoginAndCommands(t *testing.T) {
	f, url := setup(t)

	if _, err := kooper8(t, "", "whoami"); err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("before login: %v", err)
	}
	if _, err := kooper8(t, "ko8p_good\n", "login", "--url", "http://kooper8.example.com/api"); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("plain http to a remote host: %v", err)
	}
	if _, err := kooper8(t, "not-a-token\n", "login", "--url", url); err == nil {
		t.Fatal("a non-token accepted")
	}
	// An agent token is a token: the API decides (here, 401), and a good
	// one logs in as the agent, which whoami says.
	if _, err := kooper8(t, "ko8g_agent\n", "login", "--url", url); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("an agent token: %v", err)
	}
	t.Setenv("KOOPER8_CONFIG", t.TempDir()+"/agent.json")
	if out, err := kooper8(t, "ko8g_good\n", "login", "--url", url); err != nil || !strings.Contains(out, "agent sre-agent (agt_1) acting for ana@example.com") {
		t.Fatalf("agent login: %q %v", out, err)
	}
	if out, _ := kooper8(t, "", "whoami"); !strings.Contains(out, "agent sre-agent (agt_1) acting for ana@example.com, operator at most") {
		t.Fatalf("agent whoami: %q", out)
	}
	t.Setenv("KOOPER8_CONFIG", "")
	if _, err := kooper8(t, "ko8p_bad\n", "login", "--url", url); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("a bad token: %v", err)
	}
	out, err := kooper8(t, "ko8p_good\n", "login", "--url", url+"/")
	if err != nil || !strings.Contains(out, "ana@example.com (operator in default)") {
		t.Fatalf("login: %q %v", out, err)
	}
	p, _ := client.ConfigPath()
	if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("config %s: %v %v", p, st.Mode(), err)
	}
	if out, _ := kooper8(t, "", "whoami"); !strings.Contains(out, "operator in tenant default") {
		t.Fatalf("whoami: %q", out)
	}
	// The environment overrides the saved token.
	t.Setenv("KOOPER8_TOKEN", "ko8p_bad")
	if _, err := kooper8(t, "", "whoami"); err == nil {
		t.Fatal("KOOPER8_TOKEN ignored")
	}
	t.Setenv("KOOPER8_TOKEN", "")

	// Flags after positional arguments; a namespace filter.
	out, err = kooper8(t, "", "get", "c1", "pods", "-n", "shop")
	if err != nil || !strings.Contains(out, "web-1") || strings.Contains(out, "other") || !strings.Contains(out, "Running 1/1 ready, 4 restarts") {
		t.Fatalf("get: %q %v", out, err)
	}
	out, _ = kooper8(t, "", "get", "c1", "pods", "-o", "json")
	var items []any
	if json.Unmarshal([]byte(out), &items) != nil || len(items) != 2 {
		t.Fatalf("json: %q", out)
	}

	// debug: a session for the caller; the control plane names the user.
	out, err = kooper8(t, "", "debug", "c1", "shop/web-1", "--minutes", "10", "--target", "app")
	if err != nil || !strings.Contains(out, "Proposed, not granted") {
		t.Fatalf("debug: %q %v", out, err)
	}
	if b := f.bodies["POST /clusters/c1/plans"]; b["action"] != "debug_pod" || b["namespace"] != "shop" || b["name"] != "web-1" ||
		b["params"].(map[string]any)["minutes"] != "10" || b["params"].(map[string]any)["target"] != "app" || b["params"].(map[string]any)["user"] != nil {
		t.Fatalf("debug body: %v", b)
	}
	if _, err := kooper8(t, "", "debug", "c1", "web-1"); err == nil {
		t.Fatal("debug without a namespace")
	}

	out, err = kooper8(t, "", "rightsize", "c1", "--min-hours", "0")
	if err != nil || !strings.Contains(out, "Deployment shop/web") || !strings.Contains(out, "1024Mi") || !strings.Contains(out, "requested 2000m") {
		t.Fatalf("rightsize: %q %v", out, err)
	}

	out, err = kooper8(t, "", "access")
	if err != nil || !strings.Contains(out, "ar_1  carol@example.com  viewer -> operator for 1h0m0s  approved until") || !strings.Contains(out, "INC-42") {
		t.Fatalf("access: %q %v", out, err)
	}
	if out, err = kooper8(t, "", "access", "request", "operator", "--for", "30m", "--reason", "INC-43"); err != nil || !strings.Contains(out, "ar_2") {
		t.Fatalf("access request: %q %v", out, err)
	}
	if b := f.bodies["POST /access/requests"]; b["role"] != "operator" || b["duration"] != "30m" || b["reason"] != "INC-43" {
		t.Fatalf("access request body: %v", b)
	}
	if out, err = kooper8(t, "", "access", "approve", "ar_2", "--comment", "ok"); err != nil || !strings.Contains(out, "approved") {
		t.Fatalf("access approve: %q %v", out, err)
	}
	if b := f.bodies["POST /access/requests/ar_2/approve"]; b["comment"] != "ok" {
		t.Fatalf("approve body: %v", b)
	}
	if _, err := kooper8(t, "", "access", "promote", "ar_2"); err == nil {
		t.Fatal("unknown verb accepted")
	}

	out, err = kooper8(t, "", "vulns", "--severity", "critical")
	if err != nil || !strings.Contains(out, "CVE-2024-0001") || !strings.Contains(out, "3.0.13") || !strings.Contains(out, "c1:Deployment shop/web") ||
		!strings.Contains(out, "c2: not scanned: install Trivy Operator") || !strings.Contains(out, "1 critical") {
		t.Fatalf("vulns: %q %v", out, err)
	}
	if out, err = kooper8(t, "", "vulns", "--severity", "critical", "--images"); err != nil || !strings.Contains(out, "nginx:1.25") {
		t.Fatalf("vulns --images: %q %v", out, err)
	}

	out, err = kooper8(t, "", "runbook", "web", "crash")
	if err != nil || !strings.Contains(out, "inv_1") || !strings.Contains(out, "set_env Deployment shop/web (plan pl_1, done, post-condition held)") || !strings.Contains(out, "same workload") {
		t.Fatalf("runbook: %q %v", out, err)
	}
	if out, err = kooper8(t, "", "outcome", "inv_1", "wrong", "--note", "it was DNS", "--plan", "pl_2"); err != nil || !strings.Contains(out, "recorded") {
		t.Fatalf("outcome: %q %v", out, err)
	}
	if b := f.bodies["PUT /investigations/inv_1/outcome"]; b["verdict"] != "wrong" || b["note"] != "it was DNS" || b["plan"] != "pl_2" {
		t.Fatalf("outcome body: %v", b)
	}
	if _, err := kooper8(t, "", "outcome", "inv_1", "maybe"); err == nil {
		t.Fatal("outcome maybe")
	}

	out, err = kooper8(t, "", "checks")
	if err != nil || !strings.Contains(out, "failed pods") || !strings.Contains(out, "search phase:Failed") || !strings.Contains(out, "3 found, 1 new, 0 resolved") {
		t.Fatalf("checks: %q %v", out, err)
	}
	if out, err = kooper8(t, "", "checks", "add", "posture", "--type", "posture", "--min-severity", "medium", "--slack"); err != nil || !strings.Contains(out, "hc_2") {
		t.Fatalf("checks add: %q %v", out, err)
	}
	if b := f.bodies["POST /hygiene/checks"]; b["type"] != "posture" || b["minSeverity"] != "medium" || b["slack"] != true || b["every"] != "24h" {
		t.Fatalf("checks add body: %v", b)
	}
	out, err = kooper8(t, "", "checks", "run", "hc_1")
	if err != nil || !strings.Contains(out, "+ info     c1  Pod a/c") || !strings.Contains(out, "Pod a/b (resolved)") || !strings.Contains(out, "not read: c2") {
		t.Fatalf("checks run: %q %v", out, err)
	}
	if out, err = kooper8(t, "", "checks", "rm", "hc_1"); err != nil || !strings.Contains(out, "deleted") {
		t.Fatalf("checks rm: %q %v", out, err)
	}

	// search and fleet.
	out, err = kooper8(t, "", "search", "kind:Pod", "name:a b")
	if err != nil || !strings.Contains(out, "a b") || !strings.Contains(out, "3 match(es) in 2 cluster(s) (the first 1 listed") || !strings.Contains(out, "c2: not searched") {
		t.Fatalf("search: %q %v", out, err)
	}
	out, err = kooper8(t, "", "fleet")
	if err != nil || !strings.Contains(out, "2/3") || !strings.Contains(out, "v1.37.0") {
		t.Fatalf("fleet: %q %v", out, err)
	}

	// posture and who-can.
	out, err = kooper8(t, "", "posture", "c1")
	if err != nil || !strings.Contains(out, "0 critical, 1 high") || !strings.Contains(out, "ServiceAccount build/ci (ClusterRoleBinding ci") || !strings.Contains(out, "privileged") {
		t.Fatalf("posture: %q %v", out, err)
	}
	out, err = kooper8(t, "", "who-can", "c1", "create", "pods/exec", "-n", "shop")
	if err != nil || !strings.Contains(out, "Group oncall") || !strings.Contains(out, "RoleBinding shop/debuggers -> ClusterRole debugger") {
		t.Fatalf("who-can: %q %v", out, err)
	}

	// upgrade: readiness for a target.
	out, err = kooper8(t, "", "upgrade", "c1", "--to", "1.32")
	if err != nil || !strings.Contains(out, "1.31 -> 1.32: blockers found") || !strings.Contains(out, "[BLOCKER]") || !strings.Contains(out, "PodDisruptionBudget shop/db") || !strings.Contains(out, "not checked") {
		t.Fatalf("upgrade: %q %v", out, err)
	}

	// releases: who manages what.
	out, err = kooper8(t, "", "releases", "c1")
	if err != nil || !strings.Contains(out, "Argo CD") || !strings.Contains(out, "shop/web") || !strings.Contains(out, "web-1.2.0") || !strings.Contains(out, "deployed") {
		t.Fatalf("releases: %q %v", out, err)
	}

	// propose: NS/NAME and key=value parameters.
	if _, err := kooper8(t, "", "propose", "c1", "scale_deployment", "shop/web", "replicas=3", "--reason", "load", "--auto-rollback"); err != nil {
		t.Fatal(err)
	}
	b := f.bodies["POST /clusters/c1/plans"]
	if b["namespace"] != "shop" || b["name"] != "web" || b["params"].(map[string]any)["replicas"] != "3" || b["reason"] != "load" || b["autoRollback"] != true {
		t.Fatalf("propose body: %v", b)
	}
	if _, err := kooper8(t, "", "propose", "c1", "scale_deployment", "shop/web", "replicas"); err == nil {
		t.Fatal("a parameter without =")
	}

	// apply: the file's text goes as the manifest, as a proposal.
	out, err = kooper8(t, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: flags\n", "apply", "c1", "-f", "-", "-n", "shop", "--reason", "flag")
	if err != nil || !strings.Contains(out, "Proposed, not applied") {
		t.Fatalf("apply: %q %v", out, err)
	}
	if b := f.bodies["POST /clusters/c1/plans"]; b["action"] != "apply_manifest" || b["namespace"] != "shop" || !strings.Contains(b["manifest"].(string), "kind: ConfigMap") {
		t.Fatalf("apply body: %v", b)
	}
	if _, err := kooper8(t, "", "apply", "c1"); err == nil {
		t.Fatal("apply without -f")
	}

	// approve asks first, and approves the hash it showed.
	if _, err := kooper8(t, "no\n", "approve", "p1"); err == nil || !strings.Contains(err.Error(), "not confirmed") {
		t.Fatalf("unconfirmed approval: %v", err)
	}
	if _, ok := f.bodies["POST /plans/p1/approve"]; ok {
		t.Fatal("approved without confirmation")
	}
	out, err = kooper8(t, "yes\n", "approve", "p1", "--comment", "lgtm")
	if err != nil || !strings.Contains(out, "p1: approved") {
		t.Fatalf("approve: %q %v", out, err)
	}
	if b := f.bodies["POST /plans/p1/approve"]; b["hash"] != "h-123" || b["comment"] != "lgtm" {
		t.Fatalf("approve body: %v", b)
	}
	if _, err := kooper8(t, "", "execute", "p1", "--yes"); err != nil {
		t.Fatal(err)
	}

	if _, err := kooper8(t, "", "frobnicate"); err == nil {
		t.Fatal("unknown command")
	}
	if out, _ := kooper8(t, "", "help"); !strings.Contains(out, "kooper8 mcp") {
		t.Fatalf("help: %q", out)
	}
}

func TestCheckURL(t *testing.T) {
	for in, ok := range map[string]bool{
		"https://kooper8.example.com/api": true, "http://localhost:8080/api": true, "http://127.0.0.1:3000": true,
		"http://kooper8.example.com": false, "ftp://x": false, "kooper8.example.com": false, "": false,
	} {
		if _, err := client.CheckURL(in); (err == nil) != ok {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestVersion(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"version"}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	// Tests run without ldflags or a module version, so it reports dev.
	if !strings.HasPrefix(out.String(), "kooper8 dev (") {
		t.Fatalf("version: %q", out.String())
	}
}

// WS4.6: the audit log is paged in, checked on this machine and exported
// with the agent fields as columns.
func TestAudit(t *testing.T) {
	f, url := setup(t)
	if _, err := kooper8(t, "ko8p_good\n", "login", "--url", url); err != nil {
		t.Fatal(err)
	}
	prev := auditchain.Genesis
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	for i := int64(1); i <= 1203; i++ {
		r := auditchain.Record{Seq: i, Time: at.Add(time.Duration(i) * time.Second), Actor: "admin@example.com", Action: "cluster.view", PrevHash: prev}
		if i == 1200 {
			r.Actor, r.Action, r.Target = "agent:bot (agt_1)", "plan.propose", "cluster/c1"
			r.Details = map[string]string{"principalType": "agent", "agentId": "agt_1", "agentOwner": "u_1", "client": "claude-code/2.1",
				"plan": "pl_1", "reason": "=HYPERLINK(\"http://evil\")", "signingKeyId": "k1"}
		}
		r.Hash = auditchain.Hash(prev, r)
		prev = r.Hash
		f.audit = append(f.audit, r)
	}
	out, err := kooper8(t, "", "audit", "verify")
	if err != nil || !strings.Contains(out, "local:  ok, 1203 records (seq 1-1203)") || !strings.Contains(out, "from genesis") || !strings.Contains(out, "server: ok") {
		t.Fatalf("verify: %q %v", out, err)
	}

	out, err = kooper8(t, "", "audit", "export", "--format", "csv")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil || len(rows) != 1204 {
		t.Fatalf("csv: %d rows, %v", len(rows), err)
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[h] = i
	}
	agentRow := rows[1200]
	for k, want := range map[string]string{"seq": "1200", "principalType": "agent", "agentId": "agt_1", "agentOwner": "u_1",
		"client": "claude-code/2.1", "plan": "pl_1", "signingKeyId": "k1", "reason": "'=HYPERLINK(\"http://evil\")"} {
		if agentRow[col[k]] != want {
			t.Errorf("csv %s = %q, want %q", k, agentRow[col[k]], want)
		}
	}
	if rows[1][col["seq"]] != "1" || rows[1][col["hash"]] == "" {
		t.Errorf("first row: %v", rows[1])
	}

	path := t.TempDir() + "/audit.json"
	if _, err := kooper8(t, "", "audit", "export", "--out", path); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	var back []auditchain.Record
	if err := json.Unmarshal(b, &back); err != nil || len(back) != 1203 || !auditchain.Verify(back).OK {
		t.Fatalf("json export: %d records, %v", len(back), err)
	}

	// An altered record fails, on this machine, even when the server says ok.
	f.audit[1199].Details["client"] = "someone-else"
	if out, err := kooper8(t, "", "audit", "verify"); err == nil || !strings.Contains(out, "BROKEN at seq 1200") {
		t.Fatalf("tampered: %q %v", out, err)
	}
	if _, err := kooper8(t, "", "audit", "export", "--format", "xml"); err == nil {
		t.Fatal("xml accepted")
	}
}

// An agent's plan names the person it acts for, its client, and its reason
// as its own words.
func TestAgentPlan(t *testing.T) {
	_, url := setup(t)
	if _, err := kooper8(t, "ko8p_good\n", "login", "--url", url); err != nil {
		t.Fatal(err)
	}
	out, err := kooper8(t, "", "plan", "p2")
	for _, want := range []string{"proposed by agent:sre-agent (agt_1)", "an AI agent acting for ana@example.com, through claude-code/2.1",
		`its reason (its own words): "bad image tag"`} {
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("missing %q in %q (%v)", want, out, err)
		}
	}
}
