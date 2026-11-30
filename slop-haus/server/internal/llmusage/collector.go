package llmusage

import usagelib "github.com/lowaa/go-server-kit/llmusage"

// NewCollector is the llm_* counters slop-haus serves: a model has its own
// label when prices has it, and slop-haus's MCP server is named.
func NewCollector(prices usagelib.ModelSet) (*usagelib.Collector, error) {
	return usagelib.NewCollector(&usagelib.CollectorOptions{
		Models:     prices,
		MCPServers: []usagelib.MCPServer{MCPServer()},
	})
}

// MCPServer is slop-haus's own MCP server, for the usage Collector: its
// tools get a tool_category from the start, and the ones the pi extension
// registers as plain pi tools (pi has no MCP client) count as the server's.
// contracts/tools.json is the source: the name is its prefix's, and PiTools
// its console role, which the pi extension registers (both tested).
func MCPServer() usagelib.MCPServer {
	return usagelib.MCPServer{
		Name: "slop-haus",
		PiTools: []string{
			"checkin", "ticket_get", "ticket_attachment_get", "ticket_attach", "ticket_search", "ticket_comment", "ticket_edit", "ticket_create",
			"ticket_discuss", "ticket_prepare", "ticket_release", "ticket_finish",
			"ticket_scope_extend", "ticket_scope_narrow", "ticket_blocker_add", "ticket_blocker_remove",
			"integration_lock", "integration_unlock", "change_open", "change_checks", "change_merge",
			"list_proposals", "propose_discussion_answer", "propose_ready", "propose_status", "propose_review_decision",
			"propose_ticket_edit", "propose_manifest_edit", "propose_close_merged", "withdraw_proposal", "working_on", "workspace_get",
			"landing_batches", "review_request", "review_findings", "review_label",
		},
	}
}
