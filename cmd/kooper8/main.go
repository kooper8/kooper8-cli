// Command kooper8 is the kooper8 command line: cluster state, redacted
// logs, investigations and change plans, through the admin API with a
// personal access token. `kooper8 mcp` serves the same to an MCP client.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kooper8/kooper8-cli/internal/client"
	"github.com/kooper8/kooper8-cli/internal/mcp"
)

const usage = `kooper8: operate your clusters from the command line.

Setup:
  kooper8 login --url URL [--tenant T]     save the API URL and a token (read from stdin or KOOPER8_TOKEN)
  kooper8 whoami
  kooper8 version

Clusters:
  kooper8 clusters
  kooper8 get CLUSTER KIND [-n NS]         pods, deployments, nodes, events, or any collected kind
  kooper8 logs CLUSTER NS/POD [-c C] [--tail N] [--since 10m] [--previous]
  kooper8 releases CLUSTER                 Helm releases, Argo CD applications, Flux objects and what they manage
  kooper8 search QUERY... [--limit N]       one query over every cluster, e.g. kooper8 search kind:Pod phase:Failed label:app=web
  kooper8 fleet                            every cluster's version, health and security finding counts
  kooper8 rightsize CLUSTER [--days 7] [--min-hours 24]
                                       requests vs. observed use per workload, and recommended requests
  kooper8 access                           access requests (admins: the tenant's; others: their own)
  kooper8 access request ROLE --for 1h --reason TEXT
                                       ask for a higher role for a while; another admin approves
  kooper8 access approve|deny|revoke|cancel ID [--comment TEXT]
  kooper8 audit verify                     check the audit log's hash chain on this machine, and ask the server
  kooper8 audit export [--format json|csv] [--out FILE]
                                       the audit log, oldest first, with agent and policy fields as columns
  kooper8 vulns [CLUSTER] [--severity high] [--images] [--refresh]
                                       CVEs in running images (from Trivy Operator's scans), fleet-wide or one cluster
  kooper8 runbook [QUERY...] [--cluster C] past incidents people recorded, best match first (newest without a query)
  kooper8 outcome INVESTIGATION confirmed|wrong [--plan ID] [--note TEXT]
                                       record whether an investigation's root cause was right and what fixed it
  kooper8 checks [ID]                      scheduled checks and their last run; with an ID, its recent runs
  kooper8 checks add NAME --type posture|search|rightsizing [--query Q] [--cluster GLOB] [--every 24h] [--min-severity high] [--slack]
  kooper8 checks run ID | kooper8 checks rm ID run a check now (what is new and resolved since its last run) | delete it
  kooper8 posture CLUSTER [--system]        RBAC and Pod Security findings
  kooper8 who-can CLUSTER VERB RESOURCE [-n NS]
                                       who may do it, and through which binding (resource: secrets, pods/exec, deployments.apps)
  kooper8 upgrade CLUSTER [--to 1.32] [--refresh]
                                       upgrade readiness: removed APIs in use, version skew, drain blockers

Investigations (read-only, by the AI investigator):
  kooper8 investigate CLUSTER QUESTION [--focus Kind/ns/name] [--no-wait]
  kooper8 investigations [--cluster C]
  kooper8 investigation ID

Charts:
  kooper8 charts repos                     the org's chart repositories
  kooper8 charts search QUERY...           search Artifact Hub
  kooper8 charts list REPO [FILTER]        a repository's charts (--url URL for any repository)
  kooper8 charts show REPO/CHART [--version V] [--values] [--readme]

Change plans:
  kooper8 plans [--cluster C] [--state preflighted,approved]
  kooper8 plan ID
  kooper8 propose CLUSTER ACTION [NS/]NAME [key=value ...] [--reason R] [--auto-rollback]
  kooper8 debug CLUSTER NS/POD [--image I] [--target C] [--minutes N] [--reason R]
                                       propose a debug session for yourself (a person approves it)
  kooper8 apply CLUSTER -f FILE [-n NS] [--reason R] [--auto-rollback]
                                       propose a manifest (one object; - reads stdin)
  kooper8 install CLUSTER NS/RELEASE REPO/CHART --version V [-f values.yaml] [--reason R] [--auto-rollback] [--skip-crds] [--disable-hooks]
                                       propose a chart install (hub:REPO/CHART for Artifact Hub; --url URL CHART for any repository)
  kooper8 upgrade-release CLUSTER NS/RELEASE [REPO/CHART --version V] [-f values.yaml] [--reset-values] [--disable-hooks] [--reason R]
  kooper8 rollback-release CLUSTER NS/RELEASE [--to N] [--disable-hooks] [--auto-rollback] [--reason R]
  kooper8 uninstall CLUSTER NS/RELEASE [--reason R]
                                       propose removing a Helm release
  kooper8 approve ID [--comment C] [--yes]
  kooper8 reject ID --comment C
  kooper8 execute ID [--yes]

MCP:
  kooper8 mcp                              an MCP server on stdio (read tools, investigations, proposals)

Every command takes -o json. KOOPER8_URL, KOOPER8_TOKEN and KOOPER8_TENANT override the saved config; KOOPER8_CONFIG moves it.
`

// version is set by release builds:
//
//	go build -ldflags "-X main.version=v0.1.0" ./cmd/kooper8
var version = "dev"

// buildVersion is version, or for `go install ...@vX.Y.Z` (which sets no
// ldflags) the module version Go recorded in the binary.
func buildVersion() string {
	if version != "dev" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return version
}

func main() {
	client.UserAgent = "kooper8-cli/" + buildVersion()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "kooper8:", err)
		os.Exit(1)
	}
}

type cmd struct {
	ctx  context.Context
	out  io.Writer
	in   io.Reader
	fs   *flag.FlagSet
	json *bool
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(out, usage)
		return nil
	}
	name, args := args[0], args[1:]
	fs := flag.NewFlagSet("kooper8 "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	output := fs.String("o", "", "output: json")
	asJSON := new(bool)
	c := &cmd{ctx: ctx, out: out, in: in, fs: fs, json: asJSON}
	parse := func() ([]string, error) {
		pos, err := parseInterspersed(fs, args)
		if err != nil {
			return nil, fmt.Errorf("%s: %w (see kooper8 help)", name, err)
		}
		switch *output {
		case "", "table":
		case "json":
			*asJSON = true
		default:
			return nil, errors.New("-o must be json")
		}
		return pos, nil
	}
	if name == "version" {
		fmt.Fprintf(out, "kooper8 %s (%s/%s)\n", buildVersion(), runtime.GOOS, runtime.GOARCH)
		return nil
	}
	if name == "login" {
		return c.login(parse)
	}
	if name == "mcp" {
		if _, err := parse(); err != nil {
			return err
		}
		api, err := connect()
		if err != nil {
			return err
		}
		return mcp.Serve(ctx, api, in, out)
	}
	h, ok := commands[name]
	if !ok {
		return fmt.Errorf("unknown command %q (see kooper8 help)", name)
	}
	return h(c, parse)
}

// parseInterspersed allows flags after positional arguments.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		if args[0] == "--" {
			return append(pos, args[1:]...), nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func connect() (*client.Client, error) {
	cfg, err := client.Load()
	if err != nil {
		return nil, err
	}
	return client.New(cfg)
}

type handler func(c *cmd, parse func() ([]string, error)) error

var commands = map[string]handler{
	"whoami":           whoami,
	"clusters":         clusters,
	"get":              get,
	"logs":             logs,
	"releases":         releases,
	"upgrade":          upgradeCheck,
	"posture":          postureCheck,
	"rightsize":        rightsize,
	"checks":           checks,
	"runbook":          runbookSearch,
	"vulns":            vulnsCmd,
	"access":           accessCmd,
	"outcome":          outcome,
	"search":           searchFleet,
	"fleet":            fleetOverview,
	"who-can":          whoCan,
	"investigate":      investigate,
	"investigations":   investigations,
	"investigation":    investigation,
	"plans":            listPlans,
	"plan":             showPlan,
	"propose":          propose,
	"apply":            applyFile,
	"debug":            debugSession,
	"approve":          approve,
	"reject":           reject,
	"execute":          execute,
	"charts":           chartsCmd,
	"install":          installChart,
	"uninstall":        uninstallChart,
	"upgrade-release":  upgradeChart,
	"rollback-release": rollbackChart,
	"audit":            auditCmd,
}

func (c *cmd) table(rows [][]string) {
	tw := tabwriter.NewWriter(c.out, 0, 0, 2, ' ', 0)
	for _, r := range rows {
		fmt.Fprintln(tw, strings.Join(r, "\t"))
	}
	_ = tw.Flush()
}

func (c *cmd) raw(v json.RawMessage) error {
	var buf strings.Builder
	var x any
	if err := json.Unmarshal(v, &x); err != nil {
		return err
	}
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	_ = enc.Encode(x)
	_, err := io.WriteString(c.out, buf.String())
	return err
}

func args(pos []string, n int, what string) error {
	if len(pos) != n {
		return fmt.Errorf("usage: kooper8 %s", what)
	}
	return nil
}

// ---- setup ----

func (c *cmd) login(parse func() ([]string, error)) error {
	u := c.fs.String("url", "", "the API's URL, e.g. https://kooper8.example.com/api")
	tenant := c.fs.String("tenant", "", "the token's tenant (optional)")
	if _, err := parse(); err != nil {
		return err
	}
	base, err := client.CheckURL(*u)
	if err != nil {
		return err
	}
	tok := client.Env("TOKEN")
	if tok == "" {
		fmt.Fprintln(os.Stderr, "Paste an API token (make one on the console's Tokens page):")
		line, _ := bufio.NewReader(c.in).ReadString('\n')
		tok = strings.TrimSpace(line)
	}
	// ko8p_: a person's token. ko8g_: an agent identity's (the console's
	// Agents page), for an AI client through kooper8 mcp.
	if !strings.HasPrefix(tok, "ko8p_") && !strings.HasPrefix(tok, "ko8g_") {
		return errors.New("that is not a kooper8 API token (they start ko8p_, or ko8g_ for an agent)")
	}
	api, _ := client.New(client.Config{URL: base, Token: tok, Tenant: *tenant})
	var me struct {
		Email, Tenant, Role string
		Agent               *struct{ ID, Name string }
	}
	if err := api.Get(c.ctx, "/me", &me); err != nil {
		return fmt.Errorf("the token did not work: %w", err)
	}
	p, err := client.Save(api.Config)
	if err != nil {
		return err
	}
	who := me.Email
	if a := me.Agent; a != nil {
		who = fmt.Sprintf("agent %s (%s) acting for %s", a.Name, a.ID, me.Email)
	}
	fmt.Fprintf(c.out, "Logged in as %s (%s in %s). Saved to %s.\n", who, me.Role, me.Tenant, p)
	return nil
}

func whoami(c *cmd, parse func() ([]string, error)) error {
	if _, err := parse(); err != nil {
		return err
	}
	api, err := connect()
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if err := api.Get(c.ctx, "/me", &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var me struct {
		Email, Name, Tenant, Role, Via string
		Agent                          *struct{ ID, Name, OwnerEmail string }
	}
	_ = json.Unmarshal(raw, &me)
	if a := me.Agent; a != nil {
		// An agent identity's token: say so, and whom it acts for.
		fmt.Fprintf(c.out, "agent %s (%s) acting for %s, %s at most, in tenant %s, at %s\n", a.Name, a.ID, a.OwnerEmail, me.Role, me.Tenant, api.URL)
		return nil
	}
	fmt.Fprintf(c.out, "%s, %s in tenant %s, at %s\n", me.Email, me.Role, me.Tenant, api.URL)
	return nil
}

// ---- clusters ----

func clusters(c *cmd, parse func() ([]string, error)) error {
	if _, err := parse(); err != nil {
		return err
	}
	api, err := connect()
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if err := api.Get(c.ctx, "/clusters", &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var list []struct {
		ID          string
		DisplayName string
		Protocol    string
		ConnectedAt time.Time
		Hello       struct {
			AgentVersion, KubeVersion string
			WriteEnabled              bool
		}
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	rows := [][]string{{"CLUSTER", "NAME", "KUBERNETES", "AGENT", "WRITES", "CONNECTED"}}
	for _, cl := range list {
		rows = append(rows, []string{cl.ID, cl.DisplayName, cl.Hello.KubeVersion, cl.Hello.AgentVersion, onOff(cl.Hello.WriteEnabled), ago(cl.ConnectedAt)})
	}
	c.table(rows)
	return nil
}

func releases(c *cmd, parse func() ([]string, error)) error {
	pos, err := parse()
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("usage: kooper8 releases CLUSTER")
	}
	api, err := connect()
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if err := api.Get(c.ctx, "/clusters/"+client.Seg(pos[0])+"/managed", &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var v struct {
		Releases bool
		Groups   []struct {
			Tool, Kind, Namespace, Name, Chart string
			Objects                            []struct{ Kind, Namespace, Name string }
			Truncated                          bool
			Revisions                          []struct {
				Revision  int
				Status    string
				UpdatedAt *time.Time
			}
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	if len(v.Groups) == 0 {
		fmt.Fprintln(c.out, "No object is managed by Helm, Argo CD or Flux.")
		return nil
	}
	tools := map[string]string{"helm": "Helm", "argocd": "Argo CD", "flux": "Flux"}
	rows := [][]string{{"TOOL", "KIND", "NAME", "CHART", "REVISION", "STATUS", "UPDATED", "OBJECTS"}}
	for _, g := range v.Groups {
		name := g.Name
		if g.Namespace != "" {
			name = g.Namespace + "/" + g.Name
		}
		rev, status, updated := "", "", ""
		if len(g.Revisions) > 0 {
			r := g.Revisions[0]
			rev, status = fmt.Sprint(r.Revision), r.Status
			if r.UpdatedAt != nil {
				updated = ago(*r.UpdatedAt)
			}
		}
		objs := fmt.Sprint(len(g.Objects))
		if g.Truncated {
			objs += "+"
		}
		rows = append(rows, []string{tools[g.Tool], g.Kind, name, dash(g.Chart), dash(rev), dash(status), dash(updated), objs})
	}
	c.table(rows)
	if !v.Releases {
		fmt.Fprintln(c.out, "\nRelease history needs the agent installed with collect.helmReleases=true.")
	}
	return nil
}

func rightsize(c *cmd, parse func() ([]string, error)) error {
	days := c.fs.Int("days", 0, "window in days, 1-14 (default 7)")
	minHours := c.fs.Int("min-hours", -1, "hours observed before recommending (default 24)")
	pos, err := parse()
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: kooper8 rightsize CLUSTER [--days 7] [--min-hours 24]")
	}
	api, err := connect()
	if err != nil {
		return err
	}
	q := url.Values{}
	if *days > 0 {
		q.Set("days", fmt.Sprint(*days))
	}
	if *minHours >= 0 {
		q.Set("minHours", fmt.Sprint(*minHours))
	}
	var raw json.RawMessage
	if err := api.Get(c.ctx, "/clusters/"+client.Seg(pos[0])+"/rightsizing?"+q.Encode(), &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	type res struct{ CPURequestMilli, CPULimitMilli, MemRequestBytes, MemLimitBytes int64 }
	var r struct {
		Totals struct {
			RequestedCPUMilli, RecommendedCPUMilli, RequestedMemBytes, RecommendedMemBytes int64
		}
		Workloads []struct {
			Namespace, Kind, Name, Verdict string
			Pods                           int
			Current, Recommended           res
			Observed                       struct {
				Hours                                       int
				CPUTypicalMilli, CPUPeakMilli, MemPeakBytes int64
			}
			Notes []string
		}
		Unchecked []string
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	mib := func(b int64) string { return fmt.Sprintf("%dMi", b>>20) }
	rows := [][]string{{"VERDICT", "WORKLOAD", "PODS", "CPU REQ", "CPU USED", "CPU REC", "MEM REQ", "MEM PEAK", "MEM REC", "HOURS"}}
	for _, w := range r.Workloads {
		rows = append(rows, []string{w.Verdict, w.Kind + " " + w.Namespace + "/" + w.Name, fmt.Sprint(w.Pods),
			fmt.Sprintf("%dm", w.Current.CPURequestMilli), fmt.Sprintf("%dm", w.Observed.CPUTypicalMilli), fmt.Sprintf("%dm", w.Recommended.CPURequestMilli),
			mib(w.Current.MemRequestBytes), mib(w.Observed.MemPeakBytes), mib(w.Recommended.MemRequestBytes), fmt.Sprint(w.Observed.Hours)})
	}
	c.table(rows)
	t := r.Totals
	fmt.Fprintf(c.out, "\nrequested %dm CPU and %s; recommended %dm and %s (per pod figures; totals over all pods)\n",
		t.RequestedCPUMilli, mib(t.RequestedMemBytes), t.RecommendedCPUMilli, mib(t.RecommendedMemBytes))
	for _, u := range r.Unchecked {
		fmt.Fprintln(c.out, "  not checked:", u)
	}
	return nil
}

func searchFleet(c *cmd, parse func() ([]string, error)) error {
	limit := c.fs.Int("limit", 0, "most matches to list (default 200, at most 1000)")
	pos, err := parse()
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return errors.New("usage: kooper8 search QUERY... (e.g. kind:Pod phase:Failed)")
	}
	api, err := connect()
	if err != nil {
		return err
	}
	// Each argument is a term; one with spaces is quoted for the server.
	terms := make([]string, len(pos))
	for i, p := range pos {
		if strings.ContainsAny(p, " \t") {
			p = `"` + p + `"`
		}
		terms[i] = p
	}
	q := url.Values{"q": {strings.Join(terms, " ")}}
	if *limit > 0 {
		q.Set("limit", fmt.Sprint(*limit))
	}
	var raw json.RawMessage
	if err := api.Get(c.ctx, "/search?"+q.Encode(), &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var r struct {
		Total, Clusters int
		Truncated       bool
		Errors          map[string]string
		Hits            []struct{ Cluster, Kind, Namespace, Name string }
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	rows := [][]string{{"CLUSTER", "KIND", "NAMESPACE", "NAME"}}
	for _, h := range r.Hits {
		rows = append(rows, []string{h.Cluster, h.Kind, dash(h.Namespace), h.Name})
	}
	if len(r.Hits) > 0 {
		c.table(rows)
	}
	more := ""
	if r.Truncated {
		more = fmt.Sprintf(" (the first %d listed; --limit for more)", len(r.Hits))
	}
	fmt.Fprintf(c.out, "%d match(es) in %d cluster(s)%s\n", r.Total, r.Clusters, more)
	for cl, e := range r.Errors {
		fmt.Fprintf(c.out, "  %s: not searched (%s)\n", cl, e)
	}
	return nil
}

func fleetOverview(c *cmd, parse func() ([]string, error)) error {
	pos, err := parse()
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return errors.New("usage: kooper8 fleet")
	}
	api, err := connect()
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if err := api.Get(c.ctx, "/fleet/overview", &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var list []struct {
		ID, KubeVersion, Error                 string
		Nodes, NodesReady, Pods, PodsUnhealthy int
		Posture                                map[string]int
		RBACCollected                          bool
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	rows := [][]string{{"CLUSTER", "VERSION", "NODES READY", "PODS", "UNHEALTHY", "CRITICAL", "HIGH", "RBAC"}}
	for _, o := range list {
		rbac := "collected"
		if !o.RBACCollected {
			rbac = "not collected"
		}
		if o.Error != "" {
			rbac = "error: " + o.Error
		}
		rows = append(rows, []string{o.ID, dash(o.KubeVersion), fmt.Sprintf("%d/%d", o.NodesReady, o.Nodes), fmt.Sprint(o.Pods), fmt.Sprint(o.PodsUnhealthy),
			fmt.Sprint(o.Posture["critical"]), fmt.Sprint(o.Posture["high"]), rbac})
	}
	c.table(rows)
	return nil
}

func postureCheck(c *cmd, parse func() ([]string, error)) error {
	system := c.fs.Bool("system", false, "include system namespaces (kube-system and the like)")
	pos, err := parse()
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: kooper8 posture CLUSTER [--system]")
	}
	api, err := connect()
	if err != nil {
		return err
	}
	path := "/clusters/" + client.Seg(pos[0]) + "/posture"
	if *system {
		path += "?system=true"
	}
	var raw json.RawMessage
	if err := api.Get(c.ctx, path, &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var r struct {
		Findings []struct {
			Severity, Title, Detail string
			Objects                 []struct{ Kind, Namespace, Name, Note string }
		}
		Namespaces []struct {
			Name, Enforce, Suggested                string
			Workloads, FailBaseline, FailRestricted int
		}
		Counts    map[string]int
		Unchecked []string
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "%d critical, %d high, %d medium, %d low\n", r.Counts["critical"], r.Counts["high"], r.Counts["medium"], r.Counts["low"])
	for _, u := range r.Unchecked {
		fmt.Fprintln(c.out, "  not checked:", u)
	}
	for _, f := range r.Findings {
		fmt.Fprintf(c.out, "\n[%s] %s\n", strings.ToUpper(f.Severity), f.Title)
		if f.Detail != "" {
			fmt.Fprintln(c.out, "  "+f.Detail)
		}
		for _, o := range f.Objects {
			name := o.Name
			if o.Namespace != "" {
				name = o.Namespace + "/" + o.Name
			}
			line := "  - " + o.Kind + " " + name
			if o.Note != "" {
				line += " (" + o.Note + ")"
			}
			fmt.Fprintln(c.out, line)
		}
	}
	if len(r.Namespaces) > 0 {
		fmt.Fprintln(c.out)
		rows := [][]string{{"NAMESPACE", "ENFORCED", "WORKLOADS", "FAIL BASELINE", "FAIL RESTRICTED", "STRICTEST MET"}}
		for _, n := range r.Namespaces {
			rows = append(rows, []string{n.Name, dash(n.Enforce), fmt.Sprint(n.Workloads), fmt.Sprint(n.FailBaseline), fmt.Sprint(n.FailRestricted), n.Suggested})
		}
		c.table(rows)
	}
	return nil
}

func whoCan(c *cmd, parse func() ([]string, error)) error {
	ns := c.fs.String("n", "", "namespace (default: cluster-wide grants only)")
	pos, err := parse()
	if err != nil {
		return err
	}
	if len(pos) != 3 {
		return errors.New("usage: kooper8 who-can CLUSTER VERB RESOURCE [-n NAMESPACE]")
	}
	api, err := connect()
	if err != nil {
		return err
	}
	q := url.Values{"verb": {pos[1]}, "resource": {pos[2]}}
	if *ns != "" {
		q.Set("namespace", *ns)
	}
	var raw json.RawMessage
	if err := api.Get(c.ctx, "/clusters/"+client.Seg(pos[0])+"/rbac/who-can?"+q.Encode(), &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var r struct {
		Grants []struct {
			Subject                                         struct{ Kind, Name, Namespace string }
			Namespace, BindingKind, Binding, RoleKind, Role string
			ResourceNames                                   []string
			BuiltIn                                         bool
		}
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	if len(r.Grants) == 0 {
		fmt.Fprintln(c.out, "No one, through RBAC.")
		return nil
	}
	rows := [][]string{{"SUBJECT", "SCOPE", "VIA", "ONLY"}}
	for _, g := range r.Grants {
		subj := g.Subject.Kind + " " + g.Subject.Name
		if g.Subject.Namespace != "" {
			subj = g.Subject.Kind + " " + g.Subject.Namespace + "/" + g.Subject.Name
		}
		if g.BuiltIn {
			subj += " (built-in)"
		}
		scope := "cluster-wide"
		if g.Namespace != "" {
			scope = g.Namespace
		}
		rows = append(rows, []string{subj, scope, g.BindingKind + " " + g.Binding + " -> " + g.RoleKind + " " + g.Role, dash(strings.Join(g.ResourceNames, ","))})
	}
	c.table(rows)
	return nil
}

func upgradeCheck(c *cmd, parse func() ([]string, error)) error {
	to := c.fs.String("to", "", "target version (default: the next minor)")
	refresh := c.fs.Bool("refresh", false, "read the API usage again")
	pos, err := parse()
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: kooper8 upgrade CLUSTER [--to 1.32] [--refresh]")
	}
	api, err := connect()
	if err != nil {
		return err
	}
	q := url.Values{}
	if *to != "" {
		q.Set("target", *to)
	}
	if *refresh {
		q.Set("refresh", "true")
	}
	var raw json.RawMessage
	if err := api.Get(c.ctx, "/clusters/"+client.Seg(pos[0])+"/upgrade?"+q.Encode(), &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var r struct {
		Current, Target string
		Ready           bool
		Findings        []struct {
			Severity, Title, Detail string
			Objects                 []struct{ Kind, Namespace, Name string }
		}
		Unchecked []string
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	verdict := "blockers found"
	if r.Ready {
		verdict = "no blockers found"
	}
	fmt.Fprintf(c.out, "%s -> %s: %s\n", r.Current, r.Target, verdict)
	for _, u := range r.Unchecked {
		fmt.Fprintln(c.out, "  not checked:", u)
	}
	for _, f := range r.Findings {
		fmt.Fprintf(c.out, "\n[%s] %s\n", strings.ToUpper(f.Severity), f.Title)
		if f.Detail != "" {
			fmt.Fprintln(c.out, "  "+f.Detail)
		}
		for _, o := range f.Objects {
			name := o.Name
			if o.Namespace != "" {
				name = o.Namespace + "/" + o.Name
			}
			fmt.Fprintf(c.out, "  - %s %s\n", o.Kind, name)
		}
	}
	return nil
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

var kindAliases = map[string]string{
	"po": "Pod", "pod": "Pod", "pods": "Pod",
	"deploy": "Deployment", "deployment": "Deployment", "deployments": "Deployment",
	"no": "Node", "node": "Node", "nodes": "Node",
	"svc": "Service", "service": "Service", "services": "Service",
	"sts": "StatefulSet", "statefulset": "StatefulSet", "statefulsets": "StatefulSet",
	"ds": "DaemonSet", "daemonset": "DaemonSet", "daemonsets": "DaemonSet",
	"job": "Job", "jobs": "Job", "cj": "CronJob", "cronjob": "CronJob", "cronjobs": "CronJob",
	"ns": "Namespace", "namespace": "Namespace", "namespaces": "Namespace",
	"pvc": "PersistentVolumeClaim", "pvcs": "PersistentVolumeClaim",
	"rs": "ReplicaSet", "replicaset": "ReplicaSet", "replicasets": "ReplicaSet",
}

func get(c *cmd, parse func() ([]string, error)) error {
	ns := c.fs.String("n", "", "namespace")
	pos, err := parse()
	if err != nil {
		return err
	}
	if err := args(pos, 2, "get CLUSTER KIND [-n NS]"); err != nil {
		return err
	}
	api, err := connect()
	if err != nil {
		return err
	}
	cluster, kind := pos[0], pos[1]
	if strings.EqualFold(kind, "events") || strings.EqualFold(kind, "event") || kind == "ev" {
		return events(c, api, cluster, *ns)
	}
	if k, ok := kindAliases[strings.ToLower(kind)]; ok {
		kind = k
	}
	var items []map[string]any
	if err := api.Get(c.ctx, "/clusters/"+client.Seg(cluster)+"/resources/"+client.Seg(kind), &items); err != nil {
		return err
	}
	kept := items[:0]
	for _, it := range items {
		if *ns == "" || str(it, "namespace") == *ns {
			kept = append(kept, it)
		}
	}
	if *c.json {
		b, _ := json.Marshal(kept)
		return c.raw(b)
	}
	rows := [][]string{{"NAMESPACE", "NAME", "STATUS", "AGE"}}
	for _, it := range kept {
		rows = append(rows, []string{str(it, "namespace"), str(it, "name"), status(kind, it), age(str(it, "createdAt"))})
	}
	c.table(rows)
	return nil
}

func events(c *cmd, api *client.Client, cluster, ns string) error {
	var items []map[string]any
	if err := api.Get(c.ctx, "/clusters/"+client.Seg(cluster)+"/events", &items); err != nil {
		return err
	}
	kept := items[:0]
	for _, it := range items {
		if ns == "" || str(it, "namespace") == ns {
			kept = append(kept, it)
		}
	}
	if *c.json {
		b, _ := json.Marshal(kept)
		return c.raw(b)
	}
	rows := [][]string{{"LAST SEEN", "TYPE", "REASON", "OBJECT", "MESSAGE"}}
	for _, it := range kept {
		rows = append(rows, []string{age(str(it, "lastSeen")), str(it, "type"), str(it, "reason"),
			str(it, "objKind") + "/" + str(it, "namespace") + "/" + str(it, "objName"), clip(str(it, "message"), 100)})
	}
	c.table(rows)
	return nil
}

func status(kind string, it map[string]any) string {
	n := func(k string) int { f, _ := it[k].(float64); return int(f) }
	switch kind {
	case "Pod":
		restarts, ready, total := 0, 0, 0
		reason := ""
		cs, _ := it["containers"].([]any)
		for _, x := range cs {
			m, _ := x.(map[string]any)
			total++
			if b, _ := m["ready"].(bool); b {
				ready++
			}
			f, _ := m["restartCount"].(float64)
			restarts += int(f)
			if r := str(m, "reason"); r != "" && reason == "" {
				reason = r
			}
		}
		s := fmt.Sprintf("%s %d/%d ready", str(it, "phase"), ready, total)
		if reason != "" {
			s += ", " + reason
		}
		if restarts > 0 {
			s += fmt.Sprintf(", %d restarts", restarts)
		}
		return s
	case "Deployment", "StatefulSet", "ReplicaSet":
		return fmt.Sprintf("%d/%d ready", n("readyReplicas"), n("replicas"))
	case "DaemonSet":
		return fmt.Sprintf("%d/%d ready", n("ready"), n("desired"))
	case "Node":
		conds, _ := it["conditions"].(map[string]any)
		s := "Ready=" + str(conds, "Ready")
		if b, _ := it["unschedulable"].(bool); b {
			s += ", cordoned"
		}
		return s
	}
	if p := str(it, "phase"); p != "" {
		return p
	}
	return ""
}

func logs(c *cmd, parse func() ([]string, error)) error {
	container := c.fs.String("c", "", "container")
	tail := c.fs.Int("tail", 200, "lines")
	since := c.fs.Duration("since", 0, "only lines this recent, e.g. 10m")
	previous := c.fs.Bool("previous", false, "the previous (crashed) instance")
	pos, err := parse()
	if err != nil {
		return err
	}
	if err := args(pos, 2, "logs CLUSTER NS/POD"); err != nil {
		return err
	}
	ns, pod, ok := strings.Cut(pos[1], "/")
	if !ok {
		return errors.New("the pod is NAMESPACE/NAME")
	}
	api, err := connect()
	if err != nil {
		return err
	}
	body := map[string]any{"namespace": ns, "pod": pod, "container": *container, "tailLines": *tail,
		"sinceSeconds": int(since.Seconds()), "previous": *previous}
	var raw json.RawMessage
	if err := api.Do(c.ctx, "POST", "/clusters/"+client.Seg(pos[0])+"/logs", body, &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var res struct {
		Lines     []string
		Redacted  int
		Truncated bool
	}
	_ = json.Unmarshal(raw, &res)
	for _, l := range res.Lines {
		fmt.Fprintln(c.out, l)
	}
	if res.Redacted > 0 || res.Truncated {
		fmt.Fprintf(os.Stderr, "(%d values redacted; truncated: %v)\n", res.Redacted, res.Truncated)
	}
	return nil
}

// ---- investigations ----

func investigate(c *cmd, parse func() ([]string, error)) error {
	focus := c.fs.String("focus", "", "Kind/namespace/name (or Node/name)")
	noWait := c.fs.Bool("no-wait", false, "print the investigation's ID and return")
	pos, err := parse()
	if err != nil {
		return err
	}
	if len(pos) < 2 {
		return errors.New("usage: kooper8 investigate CLUSTER QUESTION")
	}
	body := map[string]any{"question": strings.Join(pos[1:], " ")}
	if *focus != "" {
		f, err := parseFocus(*focus)
		if err != nil {
			return err
		}
		body["focus"] = f
	}
	api, err := connect()
	if err != nil {
		return err
	}
	var inv struct{ ID string }
	if err := api.Do(c.ctx, "POST", "/clusters/"+client.Seg(pos[0])+"/investigations", body, &inv); err != nil {
		return err
	}
	if *noWait {
		fmt.Fprintln(c.out, inv.ID)
		return nil
	}
	fmt.Fprintf(os.Stderr, "investigating (%s)…\n", inv.ID)
	raw, err := waitInvestigation(c.ctx, api, inv.ID)
	if err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	return printInvestigation(c.out, raw)
}

func parseFocus(s string) (map[string]string, error) {
	parts := strings.Split(s, "/")
	switch {
	case len(parts) == 2 && parts[0] == "Node":
		return map[string]string{"kind": "Node", "name": parts[1]}, nil
	case len(parts) == 3:
		return map[string]string{"kind": parts[0], "namespace": parts[1], "name": parts[2]}, nil
	}
	return nil, errors.New("focus is Kind/namespace/name, or Node/name")
}

func waitInvestigation(ctx context.Context, api *client.Client, id string) (json.RawMessage, error) {
	for {
		var raw json.RawMessage
		if err := api.Get(ctx, "/investigations/"+client.Seg(id), &raw); err != nil {
			return nil, err
		}
		var st struct{ State string }
		_ = json.Unmarshal(raw, &st)
		if st.State != "running" {
			return raw, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("stopped waiting; kooper8 investigation %s shows it later", id)
		case <-time.After(2 * time.Second):
		}
	}
}

func investigations(c *cmd, parse func() ([]string, error)) error {
	cluster := c.fs.String("cluster", "", "only this cluster")
	if _, err := parse(); err != nil {
		return err
	}
	api, err := connect()
	if err != nil {
		return err
	}
	q := url.Values{}
	if *cluster != "" {
		q.Set("cluster", *cluster)
	}
	var raw json.RawMessage
	if err := api.Get(c.ctx, "/investigations?"+q.Encode(), &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var list []struct {
		ID, ClusterID, Question, State string
		CreatedAt                      time.Time
		StartedBy                      struct{ Name string }
	}
	_ = json.Unmarshal(raw, &list)
	rows := [][]string{{"ID", "CLUSTER", "STATE", "BY", "AGE", "QUESTION"}}
	for _, i := range list {
		rows = append(rows, []string{i.ID, i.ClusterID, i.State, i.StartedBy.Name, ago(i.CreatedAt), clip(i.Question, 70)})
	}
	c.table(rows)
	return nil
}

func investigation(c *cmd, parse func() ([]string, error)) error {
	pos, err := parse()
	if err != nil {
		return err
	}
	if err := args(pos, 1, "investigation ID"); err != nil {
		return err
	}
	api, err := connect()
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if err := api.Get(c.ctx, "/investigations/"+client.Seg(pos[0]), &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	return printInvestigation(c.out, raw)
}

func printInvestigation(w io.Writer, raw json.RawMessage) error {
	var inv struct {
		ID, ClusterID, Question, State, Error string
		Report                                *struct {
			Summary     string
			RootCause   claim
			Findings    []claim
			NextSteps   []struct{ Text string }
			Unsupported int
		}
	}
	if err := json.Unmarshal(raw, &inv); err != nil {
		return err
	}
	fmt.Fprintf(w, "%s on %s: %s\n%s\n", inv.ID, inv.ClusterID, inv.State, inv.Question)
	if inv.Error != "" {
		fmt.Fprintln(w, "error:", inv.Error)
	}
	r := inv.Report
	if r == nil {
		return nil
	}
	fmt.Fprintf(w, "\nSummary: %s\n\nRoot cause (%s): %s %s\n", r.Summary, r.RootCause.Confidence, r.RootCause.Text, r.RootCause.cites())
	if len(r.Findings) > 0 {
		fmt.Fprintln(w, "\nFindings:")
		for _, f := range r.Findings {
			fmt.Fprintf(w, "  - %s %s\n", f.Text, f.cites())
			for _, p := range f.Problems {
				fmt.Fprintf(w, "    ! %s\n", p)
			}
		}
	}
	if len(r.NextSteps) > 0 {
		fmt.Fprintln(w, "\nNext steps:")
		for _, s := range r.NextSteps {
			fmt.Fprintf(w, "  - %s\n", s.Text)
		}
	}
	if r.Unsupported > 0 {
		fmt.Fprintf(w, "\n%d claim(s) not supported by the evidence.\n", r.Unsupported)
	}
	return nil
}

type claim struct {
	Text, Confidence string
	Citations        []struct{ Evidence string }
	Problems         []string
}

func (c claim) cites() string {
	var ids []string
	for _, x := range c.Citations {
		ids = append(ids, x.Evidence)
	}
	if len(ids) == 0 {
		return "[uncited]"
	}
	return "[" + strings.Join(ids, ", ") + "]"
}

// ---- plans ----

func listPlans(c *cmd, parse func() ([]string, error)) error {
	cluster := c.fs.String("cluster", "", "only this cluster")
	state := c.fs.String("state", "", "comma-separated states")
	if _, err := parse(); err != nil {
		return err
	}
	api, err := connect()
	if err != nil {
		return err
	}
	q := url.Values{}
	if *cluster != "" {
		q.Set("cluster", *cluster)
	}
	if *state != "" {
		q.Set("state", *state)
	}
	var raw json.RawMessage
	if err := api.Get(c.ctx, "/plans?"+q.Encode(), &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var list []plan
	_ = json.Unmarshal(raw, &list)
	rows := [][]string{{"ID", "CLUSTER", "STATE", "ACTION", "TARGET", "BY", "AGE"}}
	for _, p := range list {
		rows = append(rows, []string{p.ID, p.ClusterID, p.State, p.Action, p.target(), p.ProposedBy.Name, ago(p.CreatedAt)})
	}
	c.table(rows)
	return nil
}

type debugReport struct {
	Session, Container, Image, Target, User, Attach string
	Minutes                                         int
	ExpiresAt                                       time.Time
	Ended                                           bool
}

type plan struct {
	ID, ClusterID, Action, Kind, Namespace, Name, Reason, State, Hash string
	Params                                                            map[string]string
	CreatedAt                                                         time.Time
	ProposedBy                                                        struct{ Name string }
	Agent                                                             *struct{ ID, Name, OwnerEmail, Client string }
	RequiredApprovals                                                 int
	Approvals                                                         []struct{ By struct{ Name string } }
	AutoRollback                                                      bool
	Preflight                                                         *struct {
		Message string
		Explain *struct {
			Summary, Impact, Undo string
			Watch                 []string
		}
		Deletes bool
		Risk    struct {
			Level   string
			Reasons []string
		}
		Blast struct {
			Pods  int
			Notes []string
		}
		Guardrails []struct {
			Rule, Effect, Message string
			Passed                bool
		}
		Diff []struct {
			Path     string
			Old, New any
		}
		Apply *struct {
			Created, Deleted, Truncated bool
			Redacted                    int
		}
		RollbackError string
		Debug         *debugReport
		Helm          *helmReport
	}
	Execution *struct {
		Error string
		Debug *debugReport
		Helm  *helmReport
	}
	Verification *struct{ Status, Detail string }
}

func (p plan) target() string {
	t := p.Kind + "/"
	if p.Namespace != "" {
		t += p.Namespace + "/"
	}
	return t + p.Name
}

func getPlan(ctx context.Context, api *client.Client, id string) (plan, json.RawMessage, error) {
	var raw json.RawMessage
	if err := api.Get(ctx, "/plans/"+client.Seg(id), &raw); err != nil {
		return plan{}, nil, err
	}
	var p plan
	return p, raw, json.Unmarshal(raw, &p)
}

func showPlan(c *cmd, parse func() ([]string, error)) error {
	pos, err := parse()
	if err != nil {
		return err
	}
	if err := args(pos, 1, "plan ID"); err != nil {
		return err
	}
	api, err := connect()
	if err != nil {
		return err
	}
	p, raw, err := getPlan(c.ctx, api, pos[0])
	if err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	printPlan(c.out, p)
	return nil
}

func printPlan(w io.Writer, p plan) {
	fmt.Fprintf(w, "%s on %s: %s\n%s %s", p.ID, p.ClusterID, p.State, p.Action, p.target())
	for k, v := range p.Params {
		fmt.Fprintf(w, " %s=%s", k, v)
	}
	fmt.Fprintf(w, "\nproposed by %s %s", p.ProposedBy.Name, ago(p.CreatedAt))
	if a := p.Agent; a != nil {
		// An AI agent: whom it acts for, and the client it named.
		fmt.Fprintf(w, "\n  an AI agent acting for %s", a.OwnerEmail)
		if a.Client != "" {
			fmt.Fprintf(w, ", through %s", a.Client)
		}
		if p.Reason != "" {
			fmt.Fprintf(w, "\n  its reason (its own words): %q", p.Reason)
		}
	} else if p.Reason != "" {
		fmt.Fprintf(w, ": %q", p.Reason)
	}
	fmt.Fprintln(w)
	if pf := p.Preflight; pf != nil {
		if e := pf.Explain; e != nil {
			fmt.Fprintf(w, "\nIn plain words: %s\n  %s\n", e.Summary, e.Impact)
			for _, x := range e.Watch {
				fmt.Fprintln(w, "  Watch: "+x)
			}
			fmt.Fprintln(w, "  Going back: "+e.Undo)
		}
		fmt.Fprintf(w, "\nDry run: risk %s", pf.Risk.Level)
		if len(pf.Risk.Reasons) > 0 {
			fmt.Fprintf(w, " (%s)", strings.Join(pf.Risk.Reasons, "; "))
		}
		fmt.Fprintf(w, ", %d pods affected\n", pf.Blast.Pods)
		if pf.Message != "" {
			fmt.Fprintln(w, "  "+pf.Message)
		}
		for _, d := range pf.Diff {
			fmt.Fprintf(w, "  %s: %v → %v\n", d.Path, show(d.Old), show(d.New))
		}
		if pf.Deletes {
			fmt.Fprintln(w, "  deletes the object")
		}
		if a := pf.Apply; a != nil {
			if a.Created {
				fmt.Fprintln(w, "  creates the object")
			}
			if a.Truncated {
				fmt.Fprintln(w, "  (more fields change than listed)")
			}
			if a.Redacted > 0 {
				fmt.Fprintf(w, "  %d value(s) redacted in this preview\n", a.Redacted)
			}
		}
		if h := pf.Helm; h != nil {
			printHelm(w, h, p.Action == "helm_install")
		}
		if d := pf.Debug; d != nil && !d.Ended {
			fmt.Fprintf(w, "  debug session %s: %s may attach to container %s (%s) for %d minutes\n", d.Session, d.User, d.Container, d.Image, d.Minutes)
		}
		if pf.RollbackError != "" {
			fmt.Fprintln(w, "  no automatic rollback: "+pf.RollbackError)
		}
		for _, g := range pf.Guardrails {
			if !g.Passed {
				fmt.Fprintf(w, "  guardrail %s (%s): %s\n", g.Rule, g.Effect, g.Message)
			}
		}
	}
	if p.Hash != "" {
		fmt.Fprintf(w, "\nHash %s; approvals %d of %d", p.Hash, len(p.Approvals), p.RequiredApprovals)
		for _, a := range p.Approvals {
			fmt.Fprintf(w, ", %s", a.By.Name)
		}
		fmt.Fprintln(w)
	}
	if p.AutoRollback {
		fmt.Fprintln(w, "Rolls back automatically if its post-condition fails.")
	}
	if p.Execution != nil && p.Execution.Error != "" {
		fmt.Fprintln(w, "Execution failed:", p.Execution.Error)
	}
	if (p.Action == "helm_install" || p.Action == "helm_upgrade" || p.Action == "helm_rollback") && p.Execution != nil && p.Execution.Helm != nil && p.Execution.Helm.Revision > 0 {
		verb := "Installed"
		if p.Action == "helm_upgrade" {
			verb = "Upgraded"
		}
		if p.Action == "helm_rollback" {
			verb = "Rolled back"
		}
		fmt.Fprintf(w, "%s: revision %d, %s\n", verb, p.Execution.Helm.Revision, p.Execution.Helm.Status)
	}
	if p.Execution != nil && p.Execution.Debug != nil && p.Execution.Debug.Attach != "" {
		d := p.Execution.Debug
		fmt.Fprintf(w, "Debug session open until %s. Attach with:\n  %s\n", d.ExpiresAt.Local().Format(time.Kitchen), d.Attach)
	}
	if v := p.Verification; v != nil {
		fmt.Fprintf(w, "Verification: %s %s\n", v.Status, v.Detail)
	}
}

func show(v any) string {
	if v == nil {
		return "∅"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func debugSession(c *cmd, parse func() ([]string, error)) error {
	image := c.fs.String("image", "busybox:1.37", "an image the agent allows (DEBUG_IMAGES)")
	target := c.fs.String("target", "", "container whose processes to see")
	minutes := c.fs.Int("minutes", 15, "length of the session")
	reason := c.fs.String("reason", "", "why")
	pos, err := parse()
	if err != nil {
		return err
	}
	usage := errors.New("usage: kooper8 debug CLUSTER NS/POD [--image I] [--target C] [--minutes N]")
	if len(pos) != 2 {
		return usage
	}
	ns, pod, ok := strings.Cut(pos[1], "/")
	if !ok {
		return usage
	}
	params := map[string]string{"image": *image, "minutes": fmt.Sprint(*minutes)}
	if *target != "" {
		params["target"] = *target
	}
	api, err := connect()
	if err != nil {
		return err
	}
	var raw json.RawMessage
	body := map[string]any{"action": "debug_pod", "namespace": ns, "name": pod, "params": params, "reason": *reason}
	if err := api.Do(c.ctx, "POST", "/clusters/"+client.Seg(pos[0])+"/plans", body, &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var p plan
	_ = json.Unmarshal(raw, &p)
	printPlan(c.out, p)
	fmt.Fprintf(c.out, "\nProposed, not granted. Once it is approved: kooper8 execute %s\n", p.ID)
	return nil
}

func propose(c *cmd, parse func() ([]string, error)) error {
	reason := c.fs.String("reason", "", "why")
	auto := c.fs.Bool("auto-rollback", false, "roll back if the post-condition fails")
	pos, err := parse()
	if err != nil {
		return err
	}
	if len(pos) < 3 {
		return errors.New("usage: kooper8 propose CLUSTER ACTION [NS/]NAME [key=value ...]")
	}
	body := map[string]any{"action": pos[1], "reason": *reason, "autoRollback": *auto}
	if ns, name, ok := strings.Cut(pos[2], "/"); ok {
		body["namespace"], body["name"] = ns, name
	} else {
		body["name"] = pos[2]
	}
	params := map[string]string{}
	for _, kv := range pos[3:] {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return fmt.Errorf("parameter %q is not key=value", kv)
		}
		params[k] = v
	}
	if len(params) > 0 {
		body["params"] = params
	}
	api, err := connect()
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if err := api.Do(c.ctx, "POST", "/clusters/"+client.Seg(pos[0])+"/plans", body, &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var p plan
	_ = json.Unmarshal(raw, &p)
	printPlan(c.out, p)
	return nil
}

// applyFile proposes one manifest (YAML or JSON) as an apply_manifest
// plan. Nothing changes until the plan is approved and executed.
func applyFile(c *cmd, parse func() ([]string, error)) error {
	file := c.fs.String("f", "", "the manifest file, or - for stdin")
	ns := c.fs.String("n", "", "namespace, when the manifest names none")
	reason := c.fs.String("reason", "", "why")
	auto := c.fs.Bool("auto-rollback", false, "roll back if the post-condition fails")
	pos, err := parse()
	if err != nil {
		return err
	}
	if err := args(pos, 1, "apply CLUSTER -f FILE"); err != nil {
		return err
	}
	if *file == "" {
		return errors.New("-f FILE is required")
	}
	var b []byte
	if *file == "-" {
		b, err = io.ReadAll(io.LimitReader(c.in, 1<<20))
	} else {
		b, err = os.ReadFile(*file)
	}
	if err != nil {
		return err
	}
	body := map[string]any{"action": "apply_manifest", "namespace": *ns, "reason": *reason, "autoRollback": *auto, "manifest": string(b)}
	api, err := connect()
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if err := api.Do(c.ctx, "POST", "/clusters/"+client.Seg(pos[0])+"/plans", body, &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var p plan
	_ = json.Unmarshal(raw, &p)
	printPlan(c.out, p)
	fmt.Fprintf(c.out, "\nProposed, not applied. It runs after approval: kooper8 approve %s, then kooper8 execute %s.\n", p.ID, p.ID)
	return nil
}

// confirm shows the plan and asks, unless --yes.
func (c *cmd) confirm(p plan, verb string, yes bool) error {
	if yes {
		return nil
	}
	printPlan(os.Stderr, p)
	fmt.Fprintf(os.Stderr, "\n%s this plan? Type yes: ", verb)
	line, _ := bufio.NewReader(c.in).ReadString('\n')
	if strings.TrimSpace(line) != "yes" {
		return errors.New("not confirmed")
	}
	return nil
}

func approve(c *cmd, parse func() ([]string, error)) error {
	comment := c.fs.String("comment", "", "comment")
	yes := c.fs.Bool("yes", false, "do not ask")
	pos, err := parse()
	if err != nil {
		return err
	}
	if err := args(pos, 1, "approve ID"); err != nil {
		return err
	}
	api, err := connect()
	if err != nil {
		return err
	}
	p, _, err := getPlan(c.ctx, api, pos[0])
	if err != nil {
		return err
	}
	if p.Hash == "" {
		return fmt.Errorf("plan %s has no preview to approve (state %s)", p.ID, p.State)
	}
	if err := c.confirm(p, "Approve", *yes); err != nil {
		return err
	}
	// The approval is bound to the hash shown: a changed plan is refused.
	return c.planAction(api, p.ID, "approve", map[string]string{"hash": p.Hash, "comment": *comment})
}

func reject(c *cmd, parse func() ([]string, error)) error {
	comment := c.fs.String("comment", "", "why (required)")
	pos, err := parse()
	if err != nil {
		return err
	}
	if err := args(pos, 1, "reject ID --comment C"); err != nil {
		return err
	}
	api, err := connect()
	if err != nil {
		return err
	}
	return c.planAction(api, pos[0], "reject", map[string]string{"comment": *comment})
}

func execute(c *cmd, parse func() ([]string, error)) error {
	yes := c.fs.Bool("yes", false, "do not ask")
	pos, err := parse()
	if err != nil {
		return err
	}
	if err := args(pos, 1, "execute ID"); err != nil {
		return err
	}
	api, err := connect()
	if err != nil {
		return err
	}
	p, _, err := getPlan(c.ctx, api, pos[0])
	if err != nil {
		return err
	}
	if err := c.confirm(p, "Execute", *yes); err != nil {
		return err
	}
	return c.planAction(api, p.ID, "execute", nil) // runs the approved preview, re-read by the server
}

func (c *cmd) planAction(api *client.Client, id, verb string, body any) error {
	var raw json.RawMessage
	if err := api.Do(c.ctx, "POST", "/plans/"+client.Seg(id)+"/"+verb, body, &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var p plan
	_ = json.Unmarshal(raw, &p)
	fmt.Fprintf(c.out, "%s: %s\n", p.ID, p.State)
	return nil
}

// ---- formatting ----

func str(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	s, _ := m[k].(string)
	return s
}

func clip(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func age(rfc string) string {
	t, err := time.Parse(time.RFC3339Nano, rfc)
	if err != nil {
		return ""
	}
	return ago(t)
}

func ago(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

type hygieneItem struct{ Cluster, Severity, Title string }

type hygieneRun struct {
	At                   time.Time
	Total, Clusters      int
	First, Truncated     bool
	Items, New, Resolved []hygieneItem
	Errors               map[string]string
}

func (c *cmd) printRun(r hygieneRun, all bool) {
	if r.First {
		fmt.Fprintf(c.out, "%s: %d found in %d cluster(s) (first run)\n", r.At.Local().Format(time.DateTime), r.Total, r.Clusters)
	} else {
		fmt.Fprintf(c.out, "%s: %d found in %d cluster(s), %d new, %d resolved\n", r.At.Local().Format(time.DateTime), r.Total, r.Clusters, len(r.New), len(r.Resolved))
	}
	for _, it := range r.New {
		fmt.Fprintf(c.out, "  + %-8s %s  %s\n", it.Severity, it.Cluster, it.Title)
	}
	for _, it := range r.Resolved {
		fmt.Fprintf(c.out, "  - %-8s %s  %s (resolved)\n", it.Severity, it.Cluster, it.Title)
	}
	if all && (r.First || len(r.New) == 0) {
		for _, it := range r.Items {
			fmt.Fprintf(c.out, "    %-8s %s  %s\n", it.Severity, it.Cluster, it.Title)
		}
		if r.Truncated {
			fmt.Fprintf(c.out, "    (the first %d of %d)\n", len(r.Items), r.Total)
		}
	}
	for cl, e := range r.Errors {
		fmt.Fprintf(c.out, "  not read: %s: %s\n", cl, e)
	}
}

// checks lists, adds, runs and deletes scheduled hygiene checks.
func checks(c *cmd, parse func() ([]string, error)) error {
	typ := c.fs.String("type", "", "posture, search or rightsizing (add)")
	query := c.fs.String("query", "", "the search (add --type search)")
	cluster := c.fs.String("cluster", "*", "cluster ID or glob (add)")
	every := c.fs.String("every", "24h", "how often: 1h to 168h (add)")
	minSev := c.fs.String("min-severity", "", "least severe posture finding: critical, high, medium, low (add; default high)")
	toSlack := c.fs.Bool("slack", false, "post new and resolved items to the tenant's Slack channel (add)")
	pos, err := parse()
	if err != nil {
		return err
	}
	api, err := connect()
	if err != nil {
		return err
	}
	usage := errors.New("usage: kooper8 checks [ID] | kooper8 checks add NAME --type T [...] | kooper8 checks run ID | kooper8 checks rm ID")
	verb := ""
	if len(pos) > 0 {
		verb = pos[0]
	}
	switch {
	case verb == "add" && len(pos) == 2:
		body := map[string]any{"name": pos[1], "type": *typ, "query": *query, "cluster": *cluster, "every": *every, "minSeverity": *minSev, "slack": *toSlack}
		var out struct{ ID, Name string }
		if err := api.Do(c.ctx, "POST", "/hygiene/checks", body, &out); err != nil {
			return err
		}
		fmt.Fprintf(c.out, "created %s (%s); its first run is within a minute, or: kooper8 checks run %s\n", out.Name, out.ID, out.ID)
		return nil
	case verb == "run" && len(pos) == 2:
		var raw json.RawMessage
		if err := api.Do(c.ctx, "POST", "/hygiene/checks/"+client.Seg(pos[1])+"/run", nil, &raw); err != nil {
			return err
		}
		if *c.json {
			return c.raw(raw)
		}
		var r hygieneRun
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		c.printRun(r, true)
		return nil
	case (verb == "rm" || verb == "delete") && len(pos) == 2:
		if err := api.Do(c.ctx, "DELETE", "/hygiene/checks/"+client.Seg(pos[1]), nil, nil); err != nil {
			return err
		}
		fmt.Fprintln(c.out, "deleted", pos[1])
		return nil
	case len(pos) == 1 && verb != "add" && verb != "run" && verb != "rm" && verb != "delete":
		var raw json.RawMessage
		if err := api.Get(c.ctx, "/hygiene/checks/"+client.Seg(pos[0])+"/runs?limit=5", &raw); err != nil {
			return err
		}
		if *c.json {
			return c.raw(raw)
		}
		var runs []hygieneRun
		if err := json.Unmarshal(raw, &runs); err != nil {
			return err
		}
		if len(runs) == 0 {
			fmt.Fprintln(c.out, "no runs yet")
		}
		for i, r := range runs {
			c.printRun(r, i == 0)
		}
		return nil
	case len(pos) == 0:
		var raw json.RawMessage
		if err := api.Get(c.ctx, "/hygiene/checks", &raw); err != nil {
			return err
		}
		if *c.json {
			return c.raw(raw)
		}
		var list []struct {
			ID, Name, Type, Cluster, Query, MinSeverity, Every string
			Slack                                              bool
			Last                                               *hygieneRun
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return err
		}
		rows := [][]string{{"ID", "NAME", "TYPE", "CLUSTERS", "EVERY", "SLACK", "LAST RUN"}}
		for _, x := range list {
			what := x.Type
			if x.Query != "" {
				what += " " + x.Query
			} else if x.MinSeverity != "" {
				what += " >=" + x.MinSeverity
			}
			last := "-"
			if x.Last != nil {
				last = fmt.Sprintf("%d found", x.Last.Total)
				if !x.Last.First {
					last += fmt.Sprintf(", %d new, %d resolved", len(x.Last.New), len(x.Last.Resolved))
				}
				last += " (" + x.Last.At.Local().Format(time.DateTime) + ")"
			}
			rows = append(rows, []string{x.ID, x.Name, what, x.Cluster, x.Every, fmt.Sprint(x.Slack), last})
		}
		c.table(rows)
		return nil
	}
	return usage
}

// runbookSearch lists recorded incidents, best match first.
func runbookSearch(c *cmd, parse func() ([]string, error)) error {
	cluster := c.fs.String("cluster", "", "prefer (with a query) or only list (without) this cluster's incidents")
	limit := c.fs.Int("limit", 20, "at most this many")
	pos, err := parse()
	if err != nil {
		return err
	}
	api, err := connect()
	if err != nil {
		return err
	}
	q := url.Values{"limit": {fmt.Sprint(*limit)}}
	if len(pos) > 0 {
		q.Set("q", strings.Join(pos, " "))
	}
	if *cluster != "" {
		q.Set("cluster", *cluster)
	}
	var raw json.RawMessage
	if err := api.Get(c.ctx, "/runbook?"+q.Encode(), &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var ms []struct {
		InvestigationID, ClusterID, Verdict, Question, RootCause, Note, RecordedBy string
		InvestigatedAt                                                             time.Time
		Focus                                                                      *struct{ Kind, Namespace, Name string }
		Fix                                                                        *struct {
			PlanID, Action, Kind, Namespace, Name, State string
			Verified                                     bool
		}
		Score float64
		Why   []string
	}
	if err := json.Unmarshal(raw, &ms); err != nil {
		return err
	}
	if len(ms) == 0 {
		fmt.Fprintln(c.out, "no recorded incident matches")
		return nil
	}
	for _, m := range ms {
		fmt.Fprintf(c.out, "%s  %s  %s  %s (by %s)\n", m.InvestigationID, m.ClusterID, m.InvestigatedAt.Local().Format(time.DateOnly), m.Verdict, m.RecordedBy)
		if m.Focus != nil {
			fmt.Fprintf(c.out, "  object:     %s %s\n", m.Focus.Kind, strings.TrimPrefix(m.Focus.Namespace+"/"+m.Focus.Name, "/"))
		}
		fmt.Fprintf(c.out, "  question:   %s\n  root cause: %s\n", m.Question, m.RootCause)
		if f := m.Fix; f != nil {
			held := ""
			if f.Verified {
				held = ", post-condition held"
			}
			fmt.Fprintf(c.out, "  fix:        %s %s %s (plan %s, %s%s)\n", f.Action, f.Kind, strings.TrimPrefix(f.Namespace+"/"+f.Name, "/"), f.PlanID, f.State, held)
		}
		if m.Note != "" {
			fmt.Fprintf(c.out, "  note:       %s\n", m.Note)
		}
		if len(m.Why) > 0 {
			fmt.Fprintf(c.out, "  matched:    %s (score %.2f)\n", strings.Join(m.Why, "; "), m.Score)
		}
	}
	return nil
}

// outcome records a person's verdict on an investigation.
func outcome(c *cmd, parse func() ([]string, error)) error {
	plan := c.fs.String("plan", "", "the change plan that fixed it")
	note := c.fs.String("note", "", "what you found (required with wrong: what the cause was)")
	pos, err := parse()
	if err != nil {
		return err
	}
	if len(pos) != 2 || (pos[1] != "confirmed" && pos[1] != "wrong") {
		return errors.New("usage: kooper8 outcome INVESTIGATION confirmed|wrong [--plan ID] [--note TEXT]")
	}
	api, err := connect()
	if err != nil {
		return err
	}
	body := map[string]string{"verdict": pos[1], "plan": *plan, "note": *note}
	if err := api.Do(c.ctx, "PUT", "/investigations/"+client.Seg(pos[0])+"/outcome", body, nil); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "recorded: %s %s; the investigator will recall it for similar incidents\n", pos[0], pos[1])
	return nil
}

// vulnsCmd prints the CVE inventory: CVEs first, or images with --images.
func vulnsCmd(c *cmd, parse func() ([]string, error)) error {
	sev := c.fs.String("severity", "high", "the least severe finding listed: critical, high, medium, low")
	byImage := c.fs.Bool("images", false, "list images (scanned or not) instead of CVEs")
	refresh := c.fs.Bool("refresh", false, "ask the agents again instead of using an answer up to 5 minutes old")
	pos, err := parse()
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return errors.New("usage: kooper8 vulns [CLUSTER] [--severity high] [--images] [--refresh]")
	}
	api, err := connect()
	if err != nil {
		return err
	}
	path := "/fleet/vulnerabilities"
	if len(pos) == 1 {
		path = "/clusters/" + client.Seg(pos[0]) + "/vulnerabilities"
	}
	q := url.Values{"minSeverity": {*sev}}
	if *refresh {
		q.Set("refresh", "true")
	}
	var raw json.RawMessage
	if err := api.Get(c.ctx, path+"?"+q.Encode(), &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	type wl struct{ Cluster, Kind, Namespace, Name, Container string }
	type count struct{ Critical, High, Medium, Low int }
	var r struct {
		Clusters []struct {
			ID, Reason     string
			Scanner        bool
			Reports, Stale int
		}
		Totals struct {
			Images, Scanned, Unscanned, Fixable, AffectedWorkloads int
			CVEs                                                   count
		}
		Images []struct {
			Image, Digest string
			Scanned       bool
			Counts        count
			Fixable       int
			Workloads     []wl
		}
		CVEs []struct {
			ID, Severity  string
			Fixable       bool
			Packages      []struct{ Name, Installed, Fixed string }
			WorkloadCount int
			Workloads     []wl
			Clusters      []string
		}
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	where := func(ws []wl, n int) string {
		var out []string
		for i, w := range ws {
			if i == 3 {
				out = append(out, fmt.Sprintf("+%d more", n-3))
				break
			}
			out = append(out, w.Cluster+":"+w.Kind+" "+w.Namespace+"/"+w.Name)
		}
		return strings.Join(out, ", ")
	}
	if *byImage {
		rows := [][]string{{"IMAGE", "SCANNED", "CRIT", "HIGH", "MED", "LOW", "FIXABLE", "WORKLOADS"}}
		for _, i := range r.Images {
			s := "no"
			if i.Scanned {
				s = "yes"
			}
			rows = append(rows, []string{i.Image, s, fmt.Sprint(i.Counts.Critical), fmt.Sprint(i.Counts.High), fmt.Sprint(i.Counts.Medium), fmt.Sprint(i.Counts.Low),
				fmt.Sprint(i.Fixable), where(i.Workloads, len(i.Workloads))})
		}
		c.table(rows)
	} else {
		rows := [][]string{{"SEVERITY", "CVE", "PACKAGE", "INSTALLED", "FIXED", "WORKLOADS"}}
		for _, v := range r.CVEs {
			var p struct{ Name, Installed, Fixed string }
			if len(v.Packages) > 0 {
				p = v.Packages[0]
			}
			fixed := p.Fixed
			if fixed == "" {
				fixed = "-"
			}
			rows = append(rows, []string{v.Severity, v.ID, p.Name, p.Installed, fixed, where(v.Workloads, v.WorkloadCount)})
		}
		c.table(rows)
	}
	t := r.Totals
	fmt.Fprintf(c.out, "\n%d image(s), %d scanned, %d not; CVEs: %d critical, %d high, %d medium, %d low (%d fixable) in %d workload(s)\n",
		t.Images, t.Scanned, t.Unscanned, t.CVEs.Critical, t.CVEs.High, t.CVEs.Medium, t.CVEs.Low, t.Fixable, t.AffectedWorkloads)
	for _, cl := range r.Clusters {
		if !cl.Scanner {
			fmt.Fprintf(c.out, "  %s: not scanned: %s\n", cl.ID, cl.Reason)
		} else if cl.Stale > 0 {
			fmt.Fprintf(c.out, "  %s: %d report(s) for images no longer running\n", cl.ID, cl.Stale)
		}
	}
	return nil
}

// accessCmd lists, asks for and decides just-in-time access.
func accessCmd(c *cmd, parse func() ([]string, error)) error {
	dur := c.fs.String("for", "1h", "how long (request): 15m to 8h")
	reason := c.fs.String("reason", "", "what you need to do, and why now (request)")
	comment := c.fs.String("comment", "", "a note on the decision (approve, deny)")
	pos, err := parse()
	if err != nil {
		return err
	}
	api, err := connect()
	if err != nil {
		return err
	}
	usage := errors.New("usage: kooper8 access | kooper8 access request ROLE --for 1h --reason TEXT | kooper8 access approve|deny|revoke|cancel ID")
	type view struct {
		ID, Email, Role, BaseRole, Effective, Reason, Duration, DecidedBy, Comment string
		CreatedAt                                                                  time.Time
		Expires                                                                    *time.Time
	}
	show := func(v view) {
		line := fmt.Sprintf("%s  %s  %s -> %s for %s  %s", v.ID, v.Email, v.BaseRole, v.Role, v.Duration, v.Effective)
		if v.Effective == "approved" && v.Expires != nil {
			line += " until " + v.Expires.Local().Format(time.DateTime)
		}
		if v.DecidedBy != "" {
			line += " (by " + v.DecidedBy + ")"
		}
		fmt.Fprintln(c.out, line)
		fmt.Fprintln(c.out, "    "+v.Reason)
	}
	switch {
	case len(pos) == 0:
		var raw json.RawMessage
		if err := api.Get(c.ctx, "/access/requests", &raw); err != nil {
			return err
		}
		if *c.json {
			return c.raw(raw)
		}
		var list []view
		if err := json.Unmarshal(raw, &list); err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(c.out, "no access requests")
		}
		for _, v := range list {
			show(v)
		}
		return nil
	case pos[0] == "request" && len(pos) == 2:
		var v view
		if err := api.Do(c.ctx, "POST", "/access/requests", map[string]string{"role": pos[1], "duration": *dur, "reason": *reason}, &v); err != nil {
			return err
		}
		fmt.Fprintf(c.out, "requested %s for %s (%s); an admin approves it in the console or with kooper8 access approve %s\n", v.Role, v.Duration, v.ID, v.ID)
		return nil
	case len(pos) == 2 && (pos[0] == "approve" || pos[0] == "deny" || pos[0] == "revoke" || pos[0] == "cancel"):
		var body any
		if *comment != "" {
			body = map[string]string{"comment": *comment}
		}
		var v view
		if err := api.Do(c.ctx, "POST", "/access/requests/"+client.Seg(pos[1])+"/"+pos[0], body, &v); err != nil {
			return err
		}
		show(v)
		return nil
	}
	return usage
}
