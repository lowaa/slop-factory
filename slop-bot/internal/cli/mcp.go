package cli

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
	"github.com/lowaa/slop-factory/slop-bot/internal/version"
	"github.com/lowaa/slop-factory/ticketing/tickets"
)

// mcpCmd runs a stdio MCP server exposing the daemon's ticket and review
// routes as tools. It talks to the daemon as whoever invokes it: a human
// with no token, or an agent with its SLOP_BOT_AGENT_TOKEN.
func (a *app) mcpCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Serve slop-bot ticket/review tools over stdio MCP",
		Args:  cobra.NoArgs,
		RunE:  a.serveMCP,
	}
}

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type mcpContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mcpToolResult struct {
	Content []mcpContent `json:"content"`
	IsError bool         `json:"isError,omitempty"`
}

func (a *app) serveMCP(cmd *cobra.Command, _ []string) error {
	sc := bufio.NewScanner(cmd.InOrStdin())
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(cmd.OutOrStdout())
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var req mcpRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(mcpResponse{JSONRPC: "2.0", Error: &mcpError{Code: -32700, Message: "parse error"}})
			continue
		}
		if resp, ok := a.handleMCP(cmd.Context(), &req); ok {
			_ = enc.Encode(resp)
		}
	}
	return sc.Err()
}

// handleMCP answers one JSON-RPC request; ok is false for notifications.
func (a *app) handleMCP(ctx context.Context, req *mcpRequest) (mcpResponse, bool) {
	respond := func(result any) (mcpResponse, bool) {
		return mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: result}, len(req.ID) > 0
	}
	if len(req.ID) == 0 {
		return mcpResponse{}, false
	}
	switch req.Method {
	case "initialize":
		return respond(map[string]any{
			"protocolVersion": protocolVersion(req.Params),
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "slop-bot", "version": version.String()},
		})
	case "ping":
		return respond(map[string]any{})
	case "tools/list":
		return respond(map[string]any{"tools": mcpTools()})
	case "tools/call":
		return a.mcpToolCall(ctx, req)
	default:
		return mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32601, Message: "method not found"}}, true
	}
}

func protocolVersion(params json.RawMessage) string {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
	if p.ProtocolVersion == "" {
		return "2024-11-05"
	}
	return p.ProtocolVersion
}

func (a *app) mcpToolCall(ctx context.Context, req *mcpRequest) (mcpResponse, bool) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: "invalid params"}}, true
	}
	text, err := a.callMCPTool(ctx, p.Name, p.Arguments)
	res := mcpToolResult{Content: []mcpContent{{Type: "text", Text: text}}}
	if err != nil {
		res.Content[0].Text, res.IsError = mcpErrorText(err), true
	}
	return mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: res}, true
}

// mcpErrorText is a refusal as an agent reads it: the message, or all of a
// refusal it has to choose from.
func mcpErrorText(err error) string {
	refused := (*control.APIError)(nil)
	if errors.As(err, &refused) && refused.Dependents != nil {
		if text, jsonErr := prettyJSON(refused.Body()); jsonErr == nil {
			return text
		}
	}
	return err.Error()
}

// mcpArgs are a tool call's JSON arguments, with required-field helpers.
type mcpArgs map[string]json.RawMessage

func (a mcpArgs) decode(key string, v any) error {
	b, ok := a[key]
	if !ok || string(b) == "null" {
		return nil
	}
	return json.Unmarshal(b, v)
}

func (a mcpArgs) text(key string) (string, error) {
	var s string
	err := a.decode(key, &s)
	return s, err
}

func (a mcpArgs) required(key string) (string, error) {
	s, err := a.text(key)
	if err != nil {
		return "", err
	}
	if s == "" {
		return "", fmt.Errorf("%s is required", key)
	}
	return s, nil
}

func (a *app) callMCPTool(ctx context.Context, name string, raw json.RawMessage) (string, error) {
	c, err := a.client()
	if err != nil {
		return "", err
	}
	args := mcpArgs{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
	}
	switch {
	case strings.HasPrefix(name, "ticket_"):
		return mcpTicketTool(ctx, c, name, args, raw)
	case name == "tell":
		return mcpDecodedCall[api.Tell](ctx, c, api.TellRoute, raw)
	case name == "attachment_upload":
		return mcpAttachmentUpload(ctx, c, raw)
	case name == "status":
		res, err := control.Call(ctx, c, api.StatusRoute, nil)
		if err != nil {
			return "", err
		}
		return prettyJSON(res)
	case name == "review_submit" || name == "review_approve" || name == "review_request_changes":
		return mcpReview(ctx, c, name, raw)
	case name == "wait":
		return mcpDecodedCall[api.Note](ctx, c, api.WaitRoute, raw)
	default:
		return "", fmt.Errorf("unknown tool %q", name)
	}
}

func mcpDecodedCall[T, R any](ctx context.Context, c *control.Client, route api.Route[T, R], raw json.RawMessage) (string, error) {
	var in T
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	return mcpCall(ctx, c, route, &in)
}

func mcpCall[Req, Res any](ctx context.Context, c *control.Client, route api.Route[Req, Res], in *Req) (string, error) {
	res, err := control.Call(ctx, c, route, in)
	if err != nil {
		return "", err
	}
	return prettyJSON(res)
}

func mcpTicketTool(ctx context.Context, c *control.Client, name string, args mcpArgs, raw json.RawMessage) (string, error) {
	switch name {
	case "ticket_list":
		return mcpTicketList(ctx, c, args)
	case "ticket_get":
		return mcpTicketGet(ctx, c, args)
	case "ticket_create":
		return mcpTicketCreate(ctx, c, raw)
	case "ticket_update":
		return mcpTicketUpdate(ctx, c, args, raw)
	case "ticket_cancel":
		return mcpTicketCancel(ctx, c, args)
	case "ticket_delete":
		return mcpTicketDelete(ctx, c, args)
	case "ticket_comment":
		return mcpTicketComment(ctx, c, args)
	case "ticket_assign":
		return mcpTicketAssign(ctx, c, args)
	case "ticket_block":
		return mcpTicketBlock(ctx, c, args, true)
	case "ticket_unblock":
		return mcpTicketBlock(ctx, c, args, false)
	default:
		return "", fmt.Errorf("unknown tool %q", name)
	}
}

func mcpTicketList(ctx context.Context, c *control.Client, args mcpArgs) (string, error) {
	var status, assignee string
	if err := args.decode("status", &status); err != nil {
		return "", err
	}
	if err := args.decode("assignee", &assignee); err != nil {
		return "", err
	}
	q := url.Values{}
	if status != "" {
		q.Set("status", status)
	}
	if assignee != "" {
		q.Set("assignee", assignee)
	}
	var opts []control.CallOption
	if len(q) > 0 {
		opts = append(opts, control.Query(q))
	}
	res, err := control.Call(ctx, c, api.ListTicketsRoute, nil, opts...)
	if err != nil {
		return "", err
	}
	return prettyJSON(res)
}

func mcpTicketGet(ctx context.Context, c *control.Client, args mcpArgs) (string, error) {
	id, err := args.required("id")
	if err != nil {
		return "", err
	}
	res, err := control.Call(ctx, c, api.GetTicketRoute, nil, control.Params(id))
	if err != nil {
		return "", err
	}
	return prettyJSON(res)
}

func mcpTicketCreate(ctx context.Context, c *control.Client, raw json.RawMessage) (string, error) {
	var in api.NewTicket
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if in.Title == "" {
		return "", fmt.Errorf("title is required")
	}
	res, err := control.Call(ctx, c, api.CreateTicketRoute, &in)
	if err != nil {
		return "", err
	}
	return prettyJSON(res)
}

func mcpTicketUpdate(ctx context.Context, c *control.Client, args mcpArgs, raw json.RawMessage) (string, error) {
	id, err := args.required("id")
	if err != nil {
		return "", err
	}
	var change api.TicketChange
	if err := json.Unmarshal(raw, &change); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	res, err := control.Call(ctx, c, api.UpdateTicketRoute, &change, control.Params(id))
	if err != nil {
		return "", err
	}
	return prettyJSON(res)
}

func mcpTicketCancel(ctx context.Context, c *control.Client, args mcpArgs) (string, error) {
	id, err := args.required("id")
	if err != nil {
		return "", err
	}
	comment, err := args.text("comment")
	if err != nil {
		return "", err
	}
	var withChildren bool
	if err := args.decode("with_children", &withChildren); err != nil {
		return "", err
	}
	var dependents *api.DependentsDecision
	if err := args.decode("dependents", &dependents); err != nil {
		return "", fmt.Errorf("invalid dependents: %w", err)
	}
	status := "cancelled"
	change := api.TicketChange{Status: &status, WithChildren: withChildren, Dependents: dependents}
	if comment != "" {
		change.Comment = &comment
	}
	res, err := control.Call(ctx, c, api.UpdateTicketRoute, &change, control.Params(id))
	if err != nil {
		return "", err
	}
	return prettyJSON(res)
}

func mcpTicketDelete(ctx context.Context, c *control.Client, args mcpArgs) (string, error) {
	id, err := args.required("id")
	if err != nil {
		return "", err
	}
	res, err := control.Call(ctx, c, api.DeleteTicketRoute, nil, control.Params(id))
	if err != nil {
		return "", err
	}
	return prettyJSON(res)
}

func mcpTicketComment(ctx context.Context, c *control.Client, args mcpArgs) (string, error) {
	id, err := args.required("id")
	if err != nil {
		return "", err
	}
	body, err := args.required("body")
	if err != nil {
		return "", err
	}
	res, err := control.Call(ctx, c, api.CommentRoute, &api.NewComment{Body: body}, control.Params(id))
	if err != nil {
		return "", err
	}
	return prettyJSON(res)
}

func mcpTicketAssign(ctx context.Context, c *control.Client, args mcpArgs) (string, error) {
	id, err := args.required("id")
	if err != nil {
		return "", err
	}
	if _, ok := args["assignee"]; !ok {
		return "", fmt.Errorf("assignee is required (\"me\", a user id, or blank to unassign)")
	}
	assignee, err := args.text("assignee")
	if err != nil {
		return "", err
	}
	res, err := control.Call(ctx, c, api.AssignRoute, &api.Assign{Assignee: assignee}, control.Params(id))
	if err != nil {
		return "", err
	}
	return prettyJSON(res)
}

func mcpTicketBlock(ctx context.Context, c *control.Client, args mcpArgs, add bool) (string, error) {
	id, err := args.required("id")
	if err != nil {
		return "", err
	}
	on, err := args.required("on")
	if err != nil {
		return "", err
	}
	if add {
		res, err := control.Call(ctx, c, api.AddBlockerRoute, &api.NewBlocker{On: on}, control.Params(id))
		if err != nil {
			return "", err
		}
		return prettyJSON(res)
	}
	res, err := control.Call(ctx, c, api.RemoveBlockerRoute, nil, control.Params(id, on))
	if err != nil {
		return "", err
	}
	return prettyJSON(res)
}

func mcpAttachmentUpload(ctx context.Context, c *control.Client, raw json.RawMessage) (string, error) {
	var in struct {
		Path        string `json:"path"`
		ContentType string `json:"content_type,omitempty"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if in.Path == "" {
		return "", fmt.Errorf("path is required")
	}
	rawBytes, err := os.ReadFile(in.Path)
	if err != nil {
		return "", err
	}
	ctype := in.ContentType
	if ctype == "" {
		ctype = mime.TypeByExtension(filepath.Ext(in.Path))
		if ctype == "" {
			ctype = http.DetectContentType(rawBytes)
		}
	}
	ctype = strings.TrimSpace(strings.Split(ctype, ";")[0])
	out, err := control.Call(ctx, c, api.UploadAttachmentRoute, &api.NewImage{
		Filename: filepath.Base(in.Path), ContentType: ctype, Data: base64.StdEncoding.EncodeToString(rawBytes),
	})
	if err != nil {
		return "", err
	}
	return prettyJSON(out)
}

func mcpReview(ctx context.Context, c *control.Client, name string, raw json.RawMessage) (string, error) {
	actions := map[string]string{"review_submit": "submit", "review_approve": "approve", "review_request_changes": "request-changes"}
	var in api.ReviewCommand
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	in.Action = actions[name]
	res, err := control.Call(ctx, c, api.ReviewRoute, &in)
	if err != nil {
		return "", err
	}
	return prettyJSON(res)
}

func prettyJSON(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	return string(b), err
}

func prop(kind, desc string) map[string]any {
	return map[string]any{"type": kind, "description": desc}
}

func strListProp(desc string) map[string]any {
	return map[string]any{"type": "array", "description": desc, "items": map[string]any{"type": "string"}}
}

func toolSchema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func mcpTools() []mcpTool {
	tools := mcpTicketTools()
	tools = append(tools, mcpReviewTools()...)
	return append(tools, mcpHumanTools()...)
}

// dependentsProp is an api.DependentsDecision.
func dependentsProp() map[string]any {
	p := toolSchema(map[string]any{
		"choice": map[string]any{"type": "string",
			"enum":        []tickets.DependentsChoice{tickets.DependentsKeepBlocked, tickets.DependentsUnblock, tickets.DependentsReplace},
			"description": "keep_blocked leaves them waiting, unblock lifts this blocker only, replace has them wait on replace_with"},
		"replace_with": prop("string", "the ticket to wait on instead, for replace"),
		"expect":       strListProp("the waiting tickets you decided for: any other is refused, to be decided afresh"),
	}, "choice")
	p["description"] = "when cancelling: what the unfinished tickets that wait on this one do"
	return p
}

func mcpTicketTools() []mcpTool {
	return []mcpTool{
		{Name: "ticket_list", Description: "List slop-bot tickets, optionally filtered by status or assignee.", InputSchema: toolSchema(map[string]any{
			"status": prop("string", "ticket status filter"), "assignee": prop("string", "assignee filter"),
		})},
		{Name: "ticket_get", Description: "Read one ticket with comments, reviews and workflow state.", InputSchema: toolSchema(map[string]any{
			"id": prop("string", "ticket id"),
		}, "id")},
		{Name: "ticket_create", Description: "File a ticket. A ticket the user files follows the workflow default; an agent's ticket follows the ticket it was filed from.", InputSchema: toolSchema(map[string]any{
			"title": prop("string", "ticket title"), "body": prop("string", "ticket body"),
			"repos": strListProp("repo names, primary first"), "assign": prop("boolean", "assign to the bot's user"),
			"status": prop("string", "initial status"), "auto_merge": prop("boolean", "allow auto merge"),
			"urgent": prop("boolean", "queue urgently"), "background": prop("boolean", "background priority"),
			"blocked_on": strListProp("tickets this waits on"), "kind": prop("string", "workflow kind: epic or task"),
			"parent":   prop("string", "parent epic ticket id"),
			"workflow": prop("boolean", "for the user's ticket, put in the team workflow (true) or keep out (false); omit for the default: the primary repo's own, then workflow.enabled. An agent's ticket follows the ticket it was filed from. The answer's workflow_choice says what decided"),
		}, "title")},
		{Name: "ticket_update", Description: "Edit a ticket's fields or status (title/body are locked when a GitHub issue owns them).", InputSchema: toolSchema(map[string]any{
			"id": prop("string", "ticket id"), "title": prop("string", "new title"), "body": prop("string", "new body"),
			"status": prop("string", "new status"), "comment": prop("string", "comment to post with the change"),
			"with_children": prop("boolean", "also cancel an epic's open children"),
			"dependents":    dependentsProp(),
			"auto_merge":    prop("boolean", "allow auto merge"),
			"urgent":        prop("boolean", "queue urgently"), "background": prop("boolean", "background priority"),
			"repos": strListProp("new repos, primary first"),
		}, "id")},
		{Name: "ticket_assign", Description: "Assign or unassign a ticket (\"me\", a user id, or blank). Assigned tickets become schedulable.", InputSchema: toolSchema(map[string]any{
			"id": prop("string", "ticket id"), "assignee": prop("string", "assignee: me, a user id, or blank"),
		}, "id", "assignee")},
		{Name: "ticket_cancel", Description: "Cancel a ticket (cancel it before deleting a ticket whose agent is live). Pass with_children to cancel an epic's open children too. Refused with their ids and your choices when unfinished tickets wait on it: call again with dependents.", InputSchema: toolSchema(map[string]any{
			"id": prop("string", "ticket id"), "comment": prop("string", "optional comment"),
			"with_children": prop("boolean", "also cancel an epic's open children"),
			"dependents":    dependentsProp(),
		}, "id")},
		{Name: "ticket_delete", Description: "Delete a ticket (human only; local tickets with no live agent; cancel first to retire a live agent).", InputSchema: toolSchema(map[string]any{
			"id": prop("string", "ticket id"),
		}, "id")},
		{Name: "ticket_comment", Description: "Comment on a ticket; a human's comment is delivered to the live agent as a prompt/steer.", InputSchema: toolSchema(map[string]any{
			"id": prop("string", "ticket id"), "body": prop("string", "comment body"),
		}, "id", "body")},
		{Name: "ticket_block", Description: "Mark a ticket blocked on another ticket.", InputSchema: toolSchema(map[string]any{
			"id": prop("string", "blocked ticket id"), "on": prop("string", "ticket it waits on"),
		}, "id", "on")},
		{Name: "ticket_unblock", Description: "Remove a blocker edge from a ticket.", InputSchema: toolSchema(map[string]any{
			"id": prop("string", "ticket id"), "on": prop("string", "blocker ticket id"),
		}, "id", "on")},
	}
}

func mcpReviewTools() []mcpTool {
	return []mcpTool{
		{Name: "review_submit", Description: "Dev role: hand the ticket to a fresh reviewer with the PR URL.", InputSchema: toolSchema(map[string]any{
			"pr": prop("string", "pull request URL"), "note": prop("string", "note for the ticket"),
		})},
		{Name: "review_approve", Description: "Reviewer role: approve the PR and wake the lead to merge.", InputSchema: toolSchema(map[string]any{
			"note": prop("string", "note for the ticket"),
		})},
		{Name: "review_request_changes", Description: "Reviewer role: request changes; the dev's context is resumed for fixes.", InputSchema: toolSchema(map[string]any{
			"note": prop("string", "note for the ticket"),
		})},
		{Name: "wait", Description: "Agent role: park between turns waiting for the workflow to wake you.", InputSchema: toolSchema(map[string]any{
			"note": prop("string", "progress note"),
		})},
	}
}

func mcpHumanTools() []mcpTool {
	return []mcpTool{
		{Name: "attachment_upload", Description: "Upload an image file and get back its URL and markdown image snippet for a ticket comment or message.", InputSchema: toolSchema(map[string]any{
			"path": prop("string", "local path to an image file"), "content_type": prop("string", "optional MIME type"),
		}, "path")},
		{Name: "status", Description: "Show every agent: ticket, state, activity, model and progress note, plus pool use.", InputSchema: toolSchema(map[string]any{})},
		{Name: "tell", Description: "Message an agent (by id or ticket id), every working agent with all, or the user. Human principal by default; interrupt stops its turn first (user, or an epic lead for its own child).", InputSchema: toolSchema(map[string]any{
			"to": prop("string", "agent id, ticket id, or user"), "text": prop("string", "message text"),
			"interrupt": prop("boolean", "interrupt the current turn first"), "all": prop("boolean", "every working agent"),
			"merge": prop("boolean", "authorise merge (user only)"),
		}, "text")},
	}
}
