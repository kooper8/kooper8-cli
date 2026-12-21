package main

// kooper8 audit verify | export: the tenant's audit log, checked and
// exported on this machine (WS4.6).

import (
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/kooper8/kooper8-cli/internal/auditchain"
	"github.com/kooper8/kooper8-cli/internal/client"
)

// auditColumns are the details given their own CSV column: who acted, as
// what and for whom, what was proposed and decided, the signing key and
// the outcome. Every detail is in the "details" column as well.
var auditColumns = []string{
	"principalType", "via", "userId", "agentId", "agentName", "agentOwner", "agentOwnerEmail", "client",
	"plan", "action", "proposedBy", "proposerAgent", "proposerAgentOwner", "proposerClient", "reason",
	"state", "guardrails", "guardrailsFailed", "risk", "hash", "comment",
	"commandId", "signingKeyId", "condition", "detail", "error",
}

const auditPage = 500

// fetchAudit reads the whole visible log, oldest first.
func fetchAudit(c *cmd, api *client.Client) ([]auditchain.Record, error) {
	var all []auditchain.Record
	var before int64
	for {
		path := "/audit?limit=" + strconv.Itoa(auditPage)
		if before > 0 {
			path += "&before=" + strconv.FormatInt(before, 10)
		}
		var page []auditchain.Record
		if err := api.Get(c.ctx, path, &page); err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) == 0 || page[len(page)-1].Seq <= 1 {
			break
		}
		next := page[len(page)-1].Seq
		if before != 0 && next >= before {
			return nil, errors.New("the audit log did not page back")
		}
		before = next
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Seq < all[j].Seq })
	return all, nil
}

func auditCmd(c *cmd, parse func() ([]string, error)) error {
	format := c.fs.String("format", "json", "export: json or csv")
	outPath := c.fs.String("out", "", "export: write to this file instead of standard output")
	pos, err := parse()
	if err != nil {
		return err
	}
	usage := errors.New("usage: kooper8 audit verify | kooper8 audit export [--format json|csv] [--out FILE]")
	if len(pos) != 1 {
		return usage
	}
	api, err := connect()
	if err != nil {
		return err
	}
	switch pos[0] {
	case "verify":
		recs, err := fetchAudit(c, api)
		if err != nil {
			return err
		}
		local := auditchain.Verify(recs)
		var server struct {
			OK       bool   `json:"ok"`
			Entries  int64  `json:"entries"`
			BrokenAt int64  `json:"brokenAt"`
			Reason   string `json:"reason"`
		}
		if err := api.Get(c.ctx, "/audit/verify", &server); err != nil {
			return err
		}
		if *c.json {
			b, _ := json.MarshalIndent(map[string]any{"local": local, "server": server}, "", "  ")
			fmt.Fprintln(c.out, string(b))
		} else {
			if local.OK {
				fmt.Fprintf(c.out, "local:  ok, %d records (seq %d-%d) checked on this machine from %s\n", local.Entries, local.From, local.To, local.Anchor)
			} else {
				fmt.Fprintf(c.out, "local:  BROKEN at seq %d: %s\n", local.Broken, local.Reason)
			}
			if server.OK {
				fmt.Fprintf(c.out, "server: ok, %d records\n", server.Entries)
			} else {
				fmt.Fprintf(c.out, "server: BROKEN at seq %d: %s\n", server.BrokenAt, server.Reason)
			}
		}
		if !local.OK || !server.OK {
			return errors.New("the audit log's hash chain does not verify")
		}
		return nil
	case "export":
		recs, err := fetchAudit(c, api)
		if err != nil {
			return err
		}
		out := c.out
		if *outPath != "" {
			f, err := os.OpenFile(*outPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
			if err != nil {
				return err
			}
			defer f.Close()
			out = f
		}
		switch *format {
		case "json":
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(recs)
		case "csv":
			return writeAuditCSV(out, recs)
		}
		return errors.New("--format must be json or csv")
	}
	return usage
}

func writeAuditCSV(out io.Writer, recs []auditchain.Record) error {
	w := csv.NewWriter(out)
	head := append([]string{"seq", "time", "actor", "event", "target"}, auditColumns...)
	head = append(head, "details", "prevHash", "hash")
	if err := w.Write(head); err != nil {
		return err
	}
	for _, r := range recs {
		row := []string{strconv.FormatInt(r.Seq, 10), r.Time.UTC().Format(time.RFC3339Nano), csvSafe(r.Actor), csvSafe(r.Action), csvSafe(r.Target)}
		for _, k := range auditColumns {
			row = append(row, csvSafe(r.Details[k]))
		}
		d, _ := json.Marshal(r.Details) // sorted keys: the hashed form
		row = append(row, csvSafe(string(d)), base64.StdEncoding.EncodeToString(r.PrevHash), base64.StdEncoding.EncodeToString(r.Hash))
		if err := w.Write(row); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

// csvSafe keeps a cell from being read as a formula by a spreadsheet: the
// log holds text from agents and clusters.
func csvSafe(s string) string {
	if s != "" && (s[0] == '=' || s[0] == '+' || s[0] == '-' || s[0] == '@' || s[0] == '\t' || s[0] == '\r') {
		return "'" + s
	}
	return s
}
