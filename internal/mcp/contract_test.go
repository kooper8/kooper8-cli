package mcp_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The only requests an MCP client can cause that are not reads: a change
// plan (which the control plane dry-runs, checks against guardrails and
// holds for a person to approve), running a plan a person approved, an
// investigation, a follow-up question to one, and a log read. No tool
// reaches direct commands, approval, rejection, tokens, guardrails or
// anything else that changes state (WS4.2, WS4.8).
var allowedWrites = []*regexp.Regexp{
	regexp.MustCompile(`^POST /clusters/[^/]+/plans$`),
	regexp.MustCompile(`^POST /clusters/[^/]+/investigations$`),
	regexp.MustCompile(`^POST /investigations/[^/]+/messages$`),
	regexp.MustCompile(`^POST /clusters/[^/]+/logs$`),
	regexp.MustCompile(`^POST /plans/[^/]+/execute$`),
}

// sample is an argument value for a property of a tool's input schema.
func sample(name string, prop map[string]any) any {
	switch prop["type"] {
	case "integer", "number":
		return 2
	case "boolean":
		return true
	case "array":
		return []any{}
	case "object":
		return map[string]any{"replicas": "2"}
	}
	if enum, ok := prop["enum"].([]any); ok && len(enum) > 0 {
		return enum[0]
	}
	switch name {
	case "cluster":
		return "c1"
	case "namespace":
		return "shop"
	case "kind":
		return "Deployment"
	case "manifest":
		return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: web\n  namespace: shop\ndata:\n  a: b\n"
	case "question", "reason", "query":
		return "why?"
	case "id":
		return "inv1"
	}
	return "web"
}

func TestEveryToolOnlyReadsOrProposes(t *testing.T) {
	s, f := start(t, "ko8p_test")
	s.call("initialize", map[string]any{"protocolVersion": "2025-06-18",
		"clientInfo": map[string]any{"name": "claude-code", "version": "2.1\r\nX-Evil: 1"}})
	list := s.call("tools/list", map[string]any{})["result"].(map[string]any)["tools"].([]any)
	if len(list) < 10 {
		t.Fatalf("only %d tools", len(list))
	}
	proposers := 0
	for _, raw := range list {
		tool := raw.(map[string]any)
		name := tool["name"].(string)
		if strings.Contains(name, "approve") || strings.Contains(name, "reject") || strings.Contains(name, "command") ||
			strings.Contains(name, "execute") && name != "execute_plan" {
			t.Errorf("tool %s: approving, rejecting and direct commands are for people", name)
		}
		ann, _ := tool["annotations"].(map[string]any)
		if destructive, _ := ann["destructiveHint"].(bool); destructive != (name == "execute_plan") {
			t.Errorf("tool %s: destructiveHint %v", name, destructive)
		}
		args := map[string]any{}
		if schema, ok := tool["inputSchema"].(map[string]any); ok {
			props, _ := schema["properties"].(map[string]any)
			for p, v := range props {
				if p == "artifact_hub" { // one chart source: repo
					continue
				}
				args[p] = sample(p, v.(map[string]any))
			}
		}
		f.mu.Lock()
		before := len(f.calls)
		f.mu.Unlock()
		s.tool(name, args)
		f.mu.Lock()
		calls := slices.Clone(f.calls[before:])
		f.mu.Unlock()
		for _, c := range calls {
			path, _, _ := strings.Cut(c, "?")
			if strings.HasPrefix(path, "GET ") {
				continue
			}
			if !slices.ContainsFunc(allowedWrites, func(re *regexp.Regexp) bool { return re.MatchString(path) }) {
				t.Errorf("tool %s sent %s: not a read, a plan proposal, an approved plan's run, an investigation or a log read", name, c)
			}
			if strings.HasSuffix(path, "/execute") && name != "execute_plan" {
				t.Errorf("tool %s ran a plan", name)
			}
			if strings.HasSuffix(path, "/plans") {
				proposers++
			}
		}
	}
	// The tools that change things were exercised and went through plans.
	if proposers < 3 {
		t.Errorf("only %d tool calls proposed a plan; the change tools were not exercised", proposers)
	}

	// Every write names the MCP client, stripped of control characters.
	f.mu.Lock()
	for _, c := range f.clients {
		if c != "claude-code/2.1X-Evil: 1" {
			t.Errorf("X-Kooper8-Client %q", c)
			break
		}
	}
	f.mu.Unlock()

	// A debug session (a shell) is never proposed through MCP.
	f.mu.Lock()
	before := len(f.calls)
	f.mu.Unlock()
	if _, isErr := s.tool("propose_change", map[string]any{"cluster": "c1", "action": "debug_pod", "namespace": "shop", "name": "web-1", "reason": "x"}); !isErr {
		t.Error("propose_change took a debug session")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != before {
		t.Errorf("a refused debug session still called the API: %v", f.calls[before:])
	}
}
