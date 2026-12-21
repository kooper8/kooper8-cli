// Package auditchain checks an kooper8 audit log's hash chain on this
// machine, from the records alone: each record's hash is
// SHA-256(prevHash || canonical JSON of the record), and the first
// record's prevHash is 32 zero bytes. It must match the control plane's
// internal/audit.Hash byte for byte (see the test vectors).
package auditchain

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"
)

// Record is an audit record as GET /audit returns it.
type Record struct {
	Seq      int64             `json:"seq"`
	Time     time.Time         `json:"time"`
	Actor    string            `json:"actor"`
	Action   string            `json:"action"`
	Target   string            `json:"target,omitempty"`
	Details  map[string]string `json:"details,omitempty"`
	PrevHash []byte            `json:"prevHash"`
	Hash     []byte            `json:"hash"`
}

var Genesis = make([]byte, sha256.Size)

// Hash is the record's hash after prev.
func Hash(prev []byte, r Record) []byte {
	details := r.Details
	if len(details) == 0 {
		details = nil
	}
	body, _ := json.Marshal(struct {
		Seq     int64             `json:"seq"`
		Time    string            `json:"time"`
		Actor   string            `json:"actor"`
		Action  string            `json:"action"`
		Target  string            `json:"target"`
		Details map[string]string `json:"details"`
	}{r.Seq, r.Time.UTC().Format(time.RFC3339Nano), r.Actor, r.Action, r.Target, details})
	h := sha256.New()
	h.Write(prev)
	h.Write(body)
	return h.Sum(nil)
}

// Result is what Verify found.
type Result struct {
	OK      bool   `json:"ok"`
	Entries int    `json:"entries"`
	From    int64  `json:"from"` // the first seq checked
	To      int64  `json:"to"`
	Anchor  string `json:"anchor"` // "genesis", or "seq N's prevHash" when older records were not given
	Broken  int64  `json:"brokenAt,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// Verify checks records in ascending seq order. When the first is seq 1
// it must follow the genesis hash; otherwise (a plan's audit window hides
// older records) the chain is checked from its stated prevHash, which
// proves the records given are unaltered and contiguous, not what came
// before them.
func Verify(recs []Record) Result {
	res := Result{OK: true, Entries: len(recs)}
	if len(recs) == 0 {
		res.Anchor = "genesis"
		return res
	}
	prev, seq := Genesis, int64(0)
	res.From, res.Anchor = recs[0].Seq, "genesis"
	if recs[0].Seq != 1 {
		prev, seq = recs[0].PrevHash, recs[0].Seq-1
		res.Anchor = fmt.Sprintf("seq %d's prevHash", recs[0].Seq)
	}
	for _, r := range recs {
		fail := func(why string) Result {
			res.OK, res.Broken, res.Reason = false, r.Seq, why
			return res
		}
		switch {
		case r.Seq != seq+1:
			return fail(fmt.Sprintf("sequence gap: %d after %d", r.Seq, seq))
		case !bytes.Equal(r.PrevHash, prev):
			return fail("prevHash does not match the previous record's hash")
		case !bytes.Equal(r.Hash, Hash(prev, r)):
			return fail("hash does not match the record: it was altered")
		}
		prev, seq, res.To = r.Hash, r.Seq, r.Seq
	}
	return res
}
