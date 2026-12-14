package auditchain

import (
	"encoding/base64"
	"testing"
	"time"
)

func b64(s string) []byte {
	b, _ := base64.StdEncoding.DecodeString(s)
	return b
}

// Vectors computed by the control plane's internal/audit.Chain.
func chain() []Record {
	r1 := Record{Seq: 1, Time: time.Date(2026, 12, 14, 10, 0, 0, 123456000, time.UTC), Actor: "agent:bot (agt_1)", Action: "plan.propose", Target: "cluster/c1",
		Details:  map[string]string{"plan": "pl_1", "principalType": "agent", "reason": "p99 > SLO, \"scale\" <up> & é"},
		PrevHash: Genesis, Hash: b64("VI6+O6ffP7/UaQS/YwsBMas74yrtdO2n+rAFGNCgNWY=")}
	r2 := Record{Seq: 2, Time: time.Date(2026, 12, 14, 10, 0, 1, 0, time.UTC), Actor: "oper8", Action: "plan.verified",
		PrevHash: r1.Hash, Hash: b64("ROH82NLkcrFEPJiaUFFmBNfm7ZlmeYco3/Ut91kgLK8=")}
	return []Record{r1, r2}
}

func TestMatchesTheControlPlane(t *testing.T) {
	if res := Verify(chain()); !res.OK || res.Entries != 2 || res.Anchor != "genesis" || res.To != 2 {
		t.Fatalf("%+v", res)
	}
	// From the second record only: anchored on its prevHash.
	if res := Verify(chain()[1:]); !res.OK || res.Anchor != "seq 2's prevHash" {
		t.Fatalf("partial: %+v", res)
	}
}

func TestDetectsTampering(t *testing.T) {
	cases := map[string]func([]Record) []Record{
		"altered detail": func(r []Record) []Record { r[0].Details["reason"] = "nothing to see"; return r },
		"altered actor":  func(r []Record) []Record { r[1].Actor = "admin"; return r },
		"altered time":   func(r []Record) []Record { r[0].Time = r[0].Time.Add(time.Microsecond); return r },
		"dropped record": func(r []Record) []Record { return append([]Record{r[0]}, Record{Seq: 3, PrevHash: r[1].Hash}) },
		"reordered":      func(r []Record) []Record { return []Record{r[1], r[0]} },
		"rehashed":       func(r []Record) []Record { r[0].Actor = "x"; r[0].Hash = Hash(Genesis, r[0]); return r },
	}
	for name, mutate := range cases {
		if res := Verify(mutate(chain())); res.OK {
			t.Errorf("%s: verified", name)
		}
	}
}
