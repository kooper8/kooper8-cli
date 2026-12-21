package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/kooper8/kooper8-cli/internal/client"
)

// The chart catalog: browse charts, and propose installing, upgrading
// and uninstalling them (helm_install / helm_upgrade / helm_uninstall
// change plans).

type helmRepo struct {
	ID, Name, Kind, URL, Username string
	HasPassword                   bool
}

// chartSource reads a chart argument:
//
//	REPO/CHART      a repository the org added, by name
//	hub:REPO/CHART  an Artifact Hub repository
//	URL CHART       with --url: any repository (when the org allows it)
func chartSource(ctx context.Context, api *client.Client, arg, adHoc string) (url.Values, string, error) {
	q := url.Values{}
	if adHoc != "" {
		q.Set("url", adHoc)
		return q, arg, nil
	}
	if rest, ok := strings.CutPrefix(arg, "hub:"); ok {
		repo, chart, ok := strings.Cut(rest, "/")
		if !ok || repo == "" || chart == "" {
			return nil, "", errors.New("an Artifact Hub chart is hub:REPO/CHART")
		}
		q.Set("artifactHub", repo)
		return q, chart, nil
	}
	repo, chart, ok := strings.Cut(arg, "/")
	if !ok || repo == "" || chart == "" {
		return nil, "", errors.New("a chart is REPO/CHART, hub:REPO/CHART, or CHART with --url URL")
	}
	var repos []helmRepo
	if err := api.Get(ctx, "/helm/repos", &repos); err != nil {
		return nil, "", err
	}
	for _, r := range repos {
		if r.Name == repo || r.ID == repo {
			q.Set("repo", r.ID)
			return q, chart, nil
		}
	}
	return nil, "", fmt.Errorf("no chart repository named %q (kooper8 charts repos lists them)", repo)
}

// charts: kooper8 charts repos | search QUERY | list REPO [--url URL] [FILTER] | show CHART [--version V] [--values]
func chartsCmd(c *cmd, parse func() ([]string, error)) error {
	adHoc := c.fs.String("url", "", "a repository URL (https:// or oci://), when the org allows any")
	version := c.fs.String("version", "", "a chart version (default: the newest stable)")
	values := c.fs.Bool("values", false, "show: print the chart's default values")
	readme := c.fs.Bool("readme", false, "show: print the chart's README")
	pos, err := parse()
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		pos = []string{"repos"}
	}
	api, err := connect()
	if err != nil {
		return err
	}
	switch pos[0] {
	case "repos":
		var raw json.RawMessage
		if err := api.Get(c.ctx, "/helm/repos", &raw); err != nil {
			return err
		}
		if *c.json {
			return c.raw(raw)
		}
		var repos []helmRepo
		_ = json.Unmarshal(raw, &repos)
		rows := [][]string{{"NAME", "KIND", "URL", "LOGIN"}}
		for _, r := range repos {
			login := "public"
			if r.Username != "" || r.HasPassword {
				login = dash(r.Username) + map[bool]string{true: " (password)", false: ""}[r.HasPassword]
			}
			rows = append(rows, []string{r.Name, r.Kind, r.URL, login})
		}
		c.table(rows)
		return nil

	case "search":
		if len(pos) < 2 {
			return errors.New("usage: kooper8 charts search QUERY")
		}
		var raw json.RawMessage
		if err := api.Get(c.ctx, "/helm/artifacthub?limit=30&q="+url.QueryEscape(strings.Join(pos[1:], " ")), &raw); err != nil {
			return err
		}
		if *c.json {
			return c.raw(raw)
		}
		var out struct {
			Packages []struct {
				Repo, Name, Version, AppVersion, Description string
				VerifiedPublisher, Official                  bool
			}
			Total int
		}
		_ = json.Unmarshal(raw, &out)
		rows := [][]string{{"CHART", "VERSION", "APP", "DESCRIPTION"}}
		for _, p := range out.Packages {
			name := "hub:" + p.Repo + "/" + p.Name
			if p.Official || p.VerifiedPublisher {
				name += " ✓"
			}
			rows = append(rows, []string{name, p.Version, dash(p.AppVersion), clip(p.Description, 60)})
		}
		c.table(rows)
		fmt.Fprintf(c.out, "\n%d found. Install one with: kooper8 install CLUSTER NS/RELEASE hub:REPO/CHART --version V\n", out.Total)
		return nil

	case "list":
		q := url.Values{}
		filter := ""
		switch {
		case *adHoc != "":
			q.Set("url", *adHoc)
			if len(pos) > 1 {
				filter = pos[1]
			}
		case len(pos) >= 2:
			src, _, err := chartSource(c.ctx, api, pos[1]+"/x", "")
			if err != nil {
				return err
			}
			q = src
			if len(pos) > 2 {
				filter = pos[2]
			}
		default:
			return errors.New("usage: kooper8 charts list REPO [FILTER] | kooper8 charts list --url URL [FILTER]")
		}
		q.Set("q", filter)
		var raw json.RawMessage
		if err := api.Get(c.ctx, "/helm/charts?"+q.Encode(), &raw); err != nil {
			return err
		}
		if *c.json {
			return c.raw(raw)
		}
		var out struct {
			Charts []struct {
				Name, LatestVersion, AppVersion, Description string
				Deprecated                                   bool
			}
		}
		_ = json.Unmarshal(raw, &out)
		rows := [][]string{{"CHART", "LATEST", "APP", "DESCRIPTION"}}
		for _, ch := range out.Charts {
			d := clip(ch.Description, 60)
			if ch.Deprecated {
				d = "(deprecated) " + d
			}
			rows = append(rows, []string{ch.Name, ch.LatestVersion, dash(ch.AppVersion), d})
		}
		c.table(rows)
		return nil

	case "show":
		if len(pos) != 2 {
			return errors.New("usage: kooper8 charts show REPO/CHART|hub:REPO/CHART [--version V] [--values] [--readme]")
		}
		q, chart, err := chartSource(c.ctx, api, pos[1], *adHoc)
		if err != nil {
			return err
		}
		q.Set("chart", chart)
		if *version == "" {
			var vs struct{ Versions []struct{ Version string } }
			if err := api.Get(c.ctx, "/helm/versions?"+q.Encode(), &vs); err != nil {
				return err
			}
			if len(vs.Versions) == 0 {
				return errors.New("the chart has no versions")
			}
			// Newest first: the newest stable one, else the newest.
			*version = vs.Versions[0].Version
			for _, v := range vs.Versions {
				if !strings.Contains(v.Version, "-") {
					*version = v.Version
					break
				}
			}
		}
		q.Set("version", *version)
		var raw json.RawMessage
		if err := api.Get(c.ctx, "/helm/detail?"+q.Encode(), &raw); err != nil {
			return err
		}
		if *c.json {
			return c.raw(raw)
		}
		var d struct {
			Name, Version, AppVersion, Description, Home, Digest, Source, KubeVersion, Readme, Values string
			Deprecated                                                                                bool
			CRDs, Templates                                                                           []string
			Dependencies                                                                              []struct{ Name, Version, Repository string }
		}
		_ = json.Unmarshal(raw, &d)
		switch {
		case *values:
			_, err := io.WriteString(c.out, d.Values)
			return err
		case *readme:
			_, err := io.WriteString(c.out, d.Readme)
			return err
		}
		fmt.Fprintf(c.out, "%s %s", d.Name, d.Version)
		if d.AppVersion != "" {
			fmt.Fprintf(c.out, " (app %s)", d.AppVersion)
		}
		if d.Deprecated {
			fmt.Fprint(c.out, " DEPRECATED")
		}
		fmt.Fprintf(c.out, "\n%s\n\nfrom   %s\ndigest %s\n", d.Description, d.Source, d.Digest)
		if d.KubeVersion != "" {
			fmt.Fprintf(c.out, "needs Kubernetes %s\n", d.KubeVersion)
		}
		if len(d.CRDs) > 0 {
			fmt.Fprintf(c.out, "installs CRDs: %s\n", strings.Join(d.CRDs, ", "))
		}
		for _, dep := range d.Dependencies {
			fmt.Fprintf(c.out, "depends on %s %s %s\n", dep.Name, dep.Version, dep.Repository)
		}
		fmt.Fprintf(c.out, "%d templates. --values prints its default values, --readme its README.\n", len(d.Templates))
		return nil
	}
	return fmt.Errorf("unknown charts command %q: repos, search, list or show", pos[0])
}

// install proposes a chart install. Nothing is installed until the plan
// is approved (when a rule asks) and executed.
func installChart(c *cmd, parse func() ([]string, error)) error {
	adHoc := c.fs.String("url", "", "a repository URL (https:// or oci://), when the org allows any")
	version := c.fs.String("version", "", "the chart version (required)")
	file := c.fs.String("f", "", "a values file (YAML), or - for stdin")
	reason := c.fs.String("reason", "", "why")
	auto := c.fs.Bool("auto-rollback", false, "uninstall if its workloads do not become ready")
	skipCRDs := c.fs.Bool("skip-crds", false, "do not install the chart's CRDs")
	noHooks := c.fs.Bool("disable-hooks", false, "do not run the chart's hooks")
	pos, err := parse()
	if err != nil {
		return err
	}
	if err := args(pos, 3, "install CLUSTER NS/RELEASE REPO/CHART --version V [-f values.yaml]"); err != nil {
		return err
	}
	if *version == "" {
		return errors.New("--version is required (kooper8 charts show lists the newest)")
	}
	ns, release, ok := strings.Cut(pos[1], "/")
	if !ok || ns == "" || release == "" {
		return errors.New("the release is NS/RELEASE")
	}
	api, err := connect()
	if err != nil {
		return err
	}
	src, chart, err := chartSource(c.ctx, api, pos[2], *adHoc)
	if err != nil {
		return err
	}
	chartReq := map[string]string{"name": chart, "version": *version}
	for k := range src {
		chartReq[k] = src.Get(k)
	}
	body := map[string]any{"action": "helm_install", "namespace": ns, "name": release, "chart": chartReq, "reason": *reason, "autoRollback": *auto}
	if *file != "" {
		var b []byte
		if *file == "-" {
			b, err = io.ReadAll(io.LimitReader(c.in, 1<<20))
		} else {
			b, err = os.ReadFile(*file)
		}
		if err != nil {
			return err
		}
		body["values"] = string(b)
	}
	params := map[string]string{}
	if *skipCRDs {
		params["skipCRDs"] = "true"
	}
	if *noHooks {
		params["disableHooks"] = "true"
	}
	if len(params) > 0 {
		body["params"] = params
	}
	return c.proposeBody(api, pos[0], body)
}

// upgrade proposes upgrading a Helm release: new values over its current
// ones (or in their place with --reset-values), on its own chart or, with
// REPO/CHART --version, another chart version.
func upgradeChart(c *cmd, parse func() ([]string, error)) error {
	adHoc := c.fs.String("url", "", "a repository URL (https:// or oci://), when the org allows any")
	version := c.fs.String("version", "", "with REPO/CHART: the chart version to move to")
	file := c.fs.String("f", "", "the values to change (YAML), or - for stdin")
	reason := c.fs.String("reason", "", "why")
	reset := c.fs.Bool("reset-values", false, "replace the release's values instead of merging over them")
	noHooks := c.fs.Bool("disable-hooks", false, "do not run the chart's hooks")
	pos, err := parse()
	if err != nil {
		return err
	}
	if len(pos) != 2 && len(pos) != 3 {
		return errors.New("usage: upgrade-release CLUSTER NS/RELEASE [REPO/CHART --version V] [-f values.yaml] [--reset-values]")
	}
	ns, release, ok := strings.Cut(pos[1], "/")
	if !ok || ns == "" || release == "" {
		return errors.New("the release is NS/RELEASE")
	}
	if len(pos) == 3 && *version == "" {
		return errors.New("--version is required with a chart (kooper8 charts show lists the newest)")
	}
	if len(pos) == 2 && *file == "" {
		return errors.New("nothing to change: give -f values.yaml, or a chart and --version")
	}
	api, err := connect()
	if err != nil {
		return err
	}
	params := map[string]string{"reuseValues": strconv.FormatBool(!*reset)}
	if *noHooks {
		params["disableHooks"] = "true"
	}
	body := map[string]any{"action": "helm_upgrade", "namespace": ns, "name": release, "reason": *reason, "params": params}
	if len(pos) == 3 {
		src, chart, err := chartSource(c.ctx, api, pos[2], *adHoc)
		if err != nil {
			return err
		}
		chartReq := map[string]string{"name": chart, "version": *version}
		for k := range src {
			chartReq[k] = src.Get(k)
		}
		body["chart"] = chartReq
	}
	if *file != "" {
		var b []byte
		if *file == "-" {
			b, err = io.ReadAll(io.LimitReader(c.in, 1<<20))
		} else {
			b, err = os.ReadFile(*file)
		}
		if err != nil {
			return err
		}
		body["values"] = string(b)
	}
	return c.proposeBody(api, pos[0], body)
}

// rollback proposes rolling a Helm release back to an earlier revision
// (--to N; without it, the one before the latest).
func rollbackChart(c *cmd, parse func() ([]string, error)) error {
	to := c.fs.Int("to", 0, "the revision to go back to (default: the one before the latest)")
	reason := c.fs.String("reason", "", "why")
	auto := c.fs.Bool("auto-rollback", false, "roll forward again if its workloads do not become ready")
	noHooks := c.fs.Bool("disable-hooks", false, "do not run the chart's hooks")
	pos, err := parse()
	if err != nil {
		return err
	}
	if err := args(pos, 2, "rollback-release CLUSTER NS/RELEASE [--to N]"); err != nil {
		return err
	}
	ns, release, ok := strings.Cut(pos[1], "/")
	if !ok || ns == "" || release == "" {
		return errors.New("the release is NS/RELEASE")
	}
	if *to < 0 {
		return errors.New("--to is a revision number")
	}
	api, err := connect()
	if err != nil {
		return err
	}
	params := map[string]string{}
	if *to > 0 {
		params["toRevision"] = strconv.Itoa(*to)
	}
	if *noHooks {
		params["disableHooks"] = "true"
	}
	body := map[string]any{"action": "helm_rollback", "namespace": ns, "name": release, "reason": *reason, "autoRollback": *auto}
	if len(params) > 0 {
		body["params"] = params
	}
	return c.proposeBody(api, pos[0], body)
}

// uninstall proposes removing a Helm release.
func uninstallChart(c *cmd, parse func() ([]string, error)) error {
	reason := c.fs.String("reason", "", "why")
	pos, err := parse()
	if err != nil {
		return err
	}
	if err := args(pos, 2, "uninstall CLUSTER NS/RELEASE"); err != nil {
		return err
	}
	ns, release, ok := strings.Cut(pos[1], "/")
	if !ok || ns == "" || release == "" {
		return errors.New("the release is NS/RELEASE")
	}
	api, err := connect()
	if err != nil {
		return err
	}
	return c.proposeBody(api, pos[0], map[string]any{"action": "helm_uninstall", "namespace": ns, "name": release, "reason": *reason})
}

func (c *cmd) proposeBody(api *client.Client, cluster string, body map[string]any) error {
	var raw json.RawMessage
	if err := api.Do(c.ctx, "POST", "/clusters/"+client.Seg(cluster)+"/plans", body, &raw); err != nil {
		return err
	}
	if *c.json {
		return c.raw(raw)
	}
	var p plan
	_ = json.Unmarshal(raw, &p)
	printPlan(c.out, p)
	fmt.Fprintf(c.out, "\nProposed, nothing changed yet. It runs after approval: kooper8 approve %s, then kooper8 execute %s.\n", p.ID, p.ID)
	return nil
}

// helmReport is the part of protocol.HelmReport the CLI prints.
type helmReport struct {
	Release, Namespace, Chart, Version, ChartDigest, Status string
	Revision, PreviousRevision, RollbackTo                  int
	PreviousVersion                                         string
	ValuesChanged                                           []string
	CRDs                                                    []string
	Truncated                                               bool
	Objects                                                 []struct {
		Kind, Namespace, Name, Hook, Error, Change string
		ClusterScoped, Verified, Exists            bool
	}
	Kept []struct{ Kind, Namespace, Name string }
}

func printHelm(w io.Writer, h *helmReport, install bool) {
	verb := "creates"
	if !install {
		verb = "removes"
	}
	fmt.Fprintf(w, "  release %s/%s", h.Namespace, h.Release)
	if h.Chart != "" {
		fmt.Fprintf(w, ", chart %s %s", h.Chart, h.Version)
	}
	if h.ChartDigest != "" {
		fmt.Fprintf(w, " (%s)", h.ChartDigest)
	}
	fmt.Fprintln(w)
	if h.PreviousRevision > 0 {
		from := ""
		if h.PreviousVersion != "" && h.PreviousVersion != h.Version {
			from = ", from chart version " + h.PreviousVersion
		}
		if h.RollbackTo > 0 {
			fmt.Fprintf(w, "  rolls back from revision %d to revision %d (as revision %d)%s\n", h.PreviousRevision, h.RollbackTo, h.PreviousRevision+1, from)
		} else {
			fmt.Fprintf(w, "  upgrades revision %d to %d%s\n", h.PreviousRevision, h.PreviousRevision+1, from)
		}
		if len(h.ValuesChanged) > 0 {
			fmt.Fprintf(w, "  values that change: %s\n", strings.Join(h.ValuesChanged, ", "))
		}
	}
	if len(h.CRDs) > 0 {
		fmt.Fprintf(w, "  installs CRDs (cluster-wide): %s\n", strings.Join(h.CRDs, ", "))
	}
	for _, o := range h.Objects {
		ref := o.Kind + " " + o.Name
		if o.Namespace != "" {
			ref = o.Kind + " " + o.Namespace + "/" + o.Name
		}
		var notes []string
		if o.Hook != "" {
			notes = append(notes, "hook "+o.Hook)
		}
		if o.ClusterScoped {
			notes = append(notes, "cluster-scoped")
		}
		switch {
		case o.Error != "":
			notes = append(notes, "REFUSED: "+o.Error)
		case o.Exists:
			notes = append(notes, "ALREADY EXISTS")
		case install && !o.Verified:
			notes = append(notes, "kind defined by the chart's CRDs: not checkable yet")
		}
		v := verb
		switch o.Change {
		case "create":
			v = "creates"
		case "update":
			v = "updates"
		case "delete":
			v = "deletes"
		}
		line := "  " + v + " " + ref
		if len(notes) > 0 {
			line += " (" + strings.Join(notes, "; ") + ")"
		}
		fmt.Fprintln(w, line)
	}
	if h.Truncated {
		fmt.Fprintln(w, "  (more objects than listed)")
	}
	for _, k := range h.Kept {
		fmt.Fprintf(w, "  keeps %s %s/%s (helm.sh/resource-policy: keep)\n", k.Kind, k.Namespace, k.Name)
	}
	if h.Revision > 0 {
		fmt.Fprintf(w, "  revision %s, %s\n", strconv.Itoa(h.Revision), h.Status)
	}
}
