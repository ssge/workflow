package main

import (
	"testing"
)

// The CLI and MCP adapters reach every R2c read with the same filters.
func TestL2cClients(t *testing.T) {
	l2cBackends(t, func(t *testing.T, h l2cHTTP) {
		timed := l2cFixture(t, "positions", "timed.bpmn")
		h.deploy(t, l2cReview, 1, timed, l2cEmptyForm)
		id := h.startAtWait(t, l2cReview, map[string]any{"amount": 2})
		type catalog = l2cPage[l2cDefinition]
		type source struct {
			ProcessKey, FileName, BPMNXML string
			Version                       int
		}
		type positions struct {
			InstanceID string
			Positions  []l2cPosition
		}
		type tasks = l2cPage[l2cTask]
		check := func(t *testing.T, defs catalog, src source, pos positions, dated, undated tasks) {
			t.Helper()
			if len(defs.Items) != 1 || defs.Items[0].ProcessKey != l2cReview || defs.Items[0].CurrentVersion != 1 {
				t.Fatalf("catalog: %+v", defs.Items)
			}
			if src.ProcessKey != l2cReview || src.Version != 1 || src.FileName != timed.Name || src.BPMNXML != timed.Content {
				t.Fatalf("source: %+v", src)
			}
			if pos.InstanceID != id || len(pos.Positions) != 1 || pos.Positions[0] != (l2cPosition{"review", "WAIT_TASK", 1}) {
				t.Fatalf("positions: %+v", pos)
			}
			if len(dated.Items) != 1 || dated.Items[0].InstanceID != id || dated.Items[0].ProcessKey != l2cReview || len(undated.Items) != 0 {
				t.Fatalf("tasks: dated %+v, undated %+v", dated.Items, undated.Items)
			}
		}
		t.Run("cli", func(t *testing.T) {
			check(t,
				l2CLIResult[catalog](t, h.l2HTTP, "definitions", "list", "--limit", "5"),
				l2CLIResult[source](t, h.l2HTTP, "definitions", "bpmn", l2cReview, "1"),
				l2CLIResult[positions](t, h.l2HTTP, "instances", "positions", id),
				l2CLIResult[tasks](t, h.l2HTTP, "tasks", "list", "--element-id", "review", "--sort", "dueAsc", "--has-due-at", "true"),
				l2CLIResult[tasks](t, h.l2HTTP, "tasks", "list", "--sort", "createdDesc", "--has-due-at", "false"))
			if _, _, status := l2RunCLI(h.l2HTTP, "definitions", "bpmn", l2cReview); status != 2 {
				t.Fatalf("definitions bpmn without VERSION: exit %d, want usage error", status)
			}
		})
		t.Run("mcp", func(t *testing.T) {
			c := l2NewMCP(t, h.l2HTTP)
			check(t,
				l2MCPCall[catalog](t, h.ctx, c, "list_definitions", map[string]any{"limit": 5}),
				l2MCPCall[source](t, h.ctx, c, "get_definition_bpmn", map[string]any{"processKey": l2cReview, "version": 1}),
				l2MCPCall[positions](t, h.ctx, c, "get_positions", map[string]any{"instanceId": id}),
				l2MCPCall[tasks](t, h.ctx, c, "list_tasks", map[string]any{"elementId": "review", "sort": "dueAsc", "hasDueAt": true}),
				l2MCPCall[tasks](t, h.ctx, c, "list_tasks", map[string]any{"sort": "createdDesc", "hasDueAt": false}))
		})
	})
}
