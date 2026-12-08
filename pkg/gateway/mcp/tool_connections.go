package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
	"github.com/hookdeck/hookdeck-cli/pkg/mcpcore"
)

var connectionsActions = mcpcore.ActionSet{
	{Name: "list", Desc: "list connections"},
	{Name: "get", Desc: "get one connection by ID or name"},

	// pause and unpause deliberately stay Write: false, so they remain
	// available in read-only mode.
	//
	// Read-only is the mode people investigate incidents in, and pausing a
	// misbehaving connection is the natural end of an investigation: you find
	// the connection flooding a destination and you stop it. Requiring a server
	// restart with --allow-write at that moment would be the wrong trade. Both
	// are also fully reversible and destroy nothing — pausing buffers delivery
	// rather than dropping events.
	//
	// This is a decision, not an oversight. Every other mutation below is gated.
	// TestWriteGuard_PauseIsNotGated fails if these are given Write: true.
	//
	// Mutates: true keeps the annotation honest about it. They are not gated,
	// but they do change delivery, so this tool must not tell a client it is a
	// pure read — a client that auto-approves ReadOnlyHint tools would otherwise
	// halt production delivery without asking anyone.
	{Name: "pause", Desc: "pause delivery on a connection. Events keep arriving and are buffered, not dropped, and unpause resumes them — this is the reversible way to stop a connection flooding a destination, and the one available without --allow-write", Mutates: true, Tool: "pause"},
	{Name: "unpause", Desc: "resume delivery on a paused connection", Mutates: true, Tool: "pause"},

	{Name: "create", Desc: "create a connection between a source and a destination", Write: true},
	{Name: "upsert", Desc: "create a connection or update the existing one with the same name", Write: true},
	{Name: "update", Desc: "update a connection", Write: true},
	{Name: "delete", Desc: "delete a connection", Write: true, Destructive: true},
	{Name: "enable", Desc: "enable a disabled connection", Write: true},
	{Name: "disable", Desc: "disable a connection. A configuration change, not an incident control: to stop delivery temporarily and buffer what arrives, use pause instead", Write: true},
}

var connectionsSpec = mcpcore.ToolSpec{
	Resource: "connections",
	Summary:  "Inspect and manage connections (routes linking sources to destinations). Results are scoped to the active project — call the projects tool first if the user has specified a project.",
	Actions:  connectionsActions,
	Props: map[string]mcpcore.Prop{
		// Every action that addresses one existing connection reads this through
		// connectionRef. list filters on name rather than id, and create and
		// upsert key on name, so neither reads it.
		"id": {Type: "string", Desc: "Connection ID or name.", Actions: []string{"get", "pause", "unpause", "update", "delete", "enable", "disable"}, ActionNotes: []mcpcore.ActionNote{
			{On: []string{"get", "pause", "unpause", "update", "delete", "enable", "disable"}, Text: "Required for %s."},
		}},
		// Read by every action: list filters on it, create/upsert/update set it,
		// and connectionRef accepts it in place of id everywhere else. Left
		// unscoped because scoping it to all of them says the same thing.
		"name": {Type: "string", Desc: "Connection name; accepted in place of id on the actions that address one connection.", ActionNotes: []mcpcore.ActionNote{
			{On: []string{"list"}, Text: "Filters on %s."},
			{On: []string{"create", "upsert", "update"}, Text: "Names the connection on %s."},
		}},
		"description": {Type: "string", Desc: "Connection description (create/upsert/update)", Write: true, Actions: []string{"create", "upsert", "update"}},
		"source_id": {Type: "string", Desc: "Source ID.", Actions: []string{"list", "create", "upsert", "update"}, ActionNotes: []mcpcore.ActionNote{
			{On: []string{"list"}, Text: "Filters on %s."},
			{On: []string{"create"}, Text: "Links the source on %s."},
			{On: []string{"upsert"}, Text: "Links the source on %s. Upsert keys on source and name, so a different source_id addresses a different connection with the same name rather than re-pointing the existing one."},
			{On: []string{"update"}, Text: "On %s it must match the source the connection already has: update cannot change it, and a different value is rejected."},
		}},
		"destination_id": {Type: "string", Desc: "Destination ID.", Actions: []string{"list", "create", "upsert", "update"}, ActionNotes: []mcpcore.ActionNote{
			{On: []string{"list"}, Text: "Filters on %s."},
			{On: []string{"create"}, Text: "Links the destination on %s."},
			{On: []string{"upsert", "update"}, Text: "On %s it must match the destination the connection already has: an existing connection's destination cannot be changed, and a different value is rejected."},
		}},
		"rules":    {Type: "array", Desc: "Ruleset applied to the connection (create/upsert/update). Array of rule objects; replaces the stored ruleset. Order matters: filter, transform and deduplicate rules run in array order, so send the full array in the intended order.", Items: &mcpcore.Prop{Type: "object"}, Write: true, Actions: []string{"create", "upsert", "update"}},
		"disabled": {Type: "boolean", Desc: "Filter disabled connections (list)", Only: []string{mcpcore.GroupRead}, Actions: []string{"list"}},
		"limit":    {Type: "integer", Desc: "Max results (list)", Only: []string{mcpcore.GroupRead}, Actions: []string{"list"}},
		"next":     {Type: "string", Desc: "Next page cursor", Only: []string{mcpcore.GroupRead}, Actions: []string{"list"}},
		"prev":     {Type: "string", Desc: "Previous page cursor", Only: []string{mcpcore.GroupRead}, Actions: []string{"list"}},
	},
	Handler: handleConnections,
}

func handleConnections(srv *mcpcore.Server) mcpsdk.ToolHandler {
	client := srv.Client()
	return func(ctx context.Context, req *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
		if r := srv.RequireAuth(); r != nil {
			return r, nil
		}

		in, err := mcpcore.ParseInput(req.Params.Arguments)
		if err != nil {
			return mcpcore.ErrorResult(err.Error()), nil
		}

		action, blocked := mcpcore.DispatchWithDefault(srv, connectionsActions, in.String("action"), "list")
		if blocked != nil {
			return blocked, nil
		}

		switch action {
		case "list":
			return connectionsList(ctx, client, in)
		case "get":
			return connectionsGet(ctx, client, in)
		case "pause":
			return connectionsPause(ctx, client, in)
		case "unpause":
			return connectionsUnpause(ctx, client, in)
		case "create":
			return connectionsCreate(ctx, client, in)
		case "upsert":
			return connectionsUpsert(ctx, client, in)
		case "update":
			return connectionsUpdate(ctx, client, in)
		case "delete":
			return connectionsDelete(ctx, client, in)
		case "enable":
			return connectionsSetEnabled(ctx, client, in, "enable")
		default:
			return connectionsSetEnabled(ctx, client, in, "disable")
		}
	}
}

// connectionRequest builds the create/upsert/update body from the tool input.
func connectionRequest(in mcpcore.Input) (*hookdeck.ConnectionCreateRequest, error) {
	req := &hookdeck.ConnectionCreateRequest{
		Name:          mcpcore.OptionalStringPtr(in, "name"),
		Description:   (*hookdeck.ClearableString)(mcpcore.OptionalStringPtr(in, "description")),
		SourceID:      mcpcore.OptionalStringPtr(in, "source_id"),
		DestinationID: mcpcore.OptionalStringPtr(in, "destination_id"),
	}
	rules, err := ruleList(in, "rules")
	if err != nil {
		return nil, err
	}
	// Keyed off whether the caller mentioned rules at all, not off whether any
	// came back, matching `connection update`'s handling of its --rules flag.
	//
	// An explicit [] has to reach the API to clear the ruleset. An absent key
	// has to be omitted entirely: assigning unconditionally took the address of
	// a nil slice, which marshalled as "rules": null, and the API rejects that
	// with "rules must be an array". Every create, upsert and update that did
	// not spell out a ruleset failed — which is the first call an agent is
	// likely to make against this tool.
	if _, mentioned := in["rules"]; mentioned {
		if rules == nil {
			rules = []hookdeck.Rule{}
		}
		req.Rules = &rules
	}
	return req, nil
}

// ruleList reads the connection ruleset, which the API models as an ordered
// array of rule objects.
func ruleList(in mcpcore.Input, key string) ([]hookdeck.Rule, error) {
	v, ok := in[key]
	if !ok || v == nil {
		return nil, nil
	}
	arr, ok := v.([]interface{})
	if !ok {
		return nil, fmt.Errorf("%s must be an array of rule objects", key)
	}
	rules := make([]hookdeck.Rule, 0, len(arr))
	for i, item := range arr {
		m, ok := item.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("%s[%d] must be a rule object", key, i)
		}
		rules = append(rules, hookdeck.Rule(m))
	}
	return rules, nil
}

func connectionsCreate(ctx context.Context, client *hookdeck.Client, in mcpcore.Input) (*mcpsdk.CallToolResult, error) {
	req, err := connectionRequest(in)
	if err != nil {
		return mcpcore.ErrorResult(err.Error()), nil
	}
	conn, err := client.CreateConnection(ctx, req)
	if err != nil {
		return mcpcore.ErrorResult(mcpcore.TranslateAPIError(err)), nil
	}
	return mcpcore.JSONResultEnvelopeForClient(conn, client)
}

func connectionsUpsert(ctx context.Context, client *hookdeck.Client, in mcpcore.Input) (*mcpsdk.CallToolResult, error) {
	// Upsert matches on name, so without one the API cannot tell which
	// connection to update and would create a new one on every call.
	if _, err := mcpcore.RequireString(in, "name", "upsert"); err != nil {
		return mcpcore.ErrorResult(err.Error()), nil
	}
	req, err := connectionRequest(in)
	if err != nil {
		return mcpcore.ErrorResult(err.Error()), nil
	}
	// Upsert never re-points an existing connection's destination, so a
	// different destination_id would be dropped and the call reported as a
	// success (#466). Compare against the stored connection before writing.
	if req.DestinationID != nil {
		candidates, err := client.FindConnectionsByName(ctx, *req.Name)
		if err != nil {
			return mcpcore.ErrorResult(mcpcore.TranslateAPIError(err)), nil
		}
		// A different source_id addresses a different connection with the same
		// name (the endpoint keys on source and name), which may have any
		// destination.
		existing, sameConnection, err := hookdeck.SelectConnectionForUpsert(candidates, *req.Name, derefString(req.SourceID), "")
		if err != nil {
			return mcpcore.ErrorResult(err.Error()), nil
		}
		if sameConnection {
			if err := hookdeck.CheckConnectionSidesUnchanged(existing, "", "", derefString(req.DestinationID), ""); err != nil {
				return mcpcore.ErrorResult(err.Error()), nil
			}
		}
	}
	conn, err := client.UpsertConnection(ctx, req)
	if err != nil {
		return mcpcore.ErrorResult(mcpcore.TranslateAPIError(err)), nil
	}
	return mcpcore.JSONResultEnvelopeForClient(conn, client)
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func connectionsUpdate(ctx context.Context, client *hookdeck.Client, in mcpcore.Input) (*mcpsdk.CallToolResult, error) {
	id, err := connectionIDFromInput(ctx, client, in, "update")
	if err != nil {
		return mcpcore.ErrorResult(err.Error()), nil
	}
	req, err := connectionRequest(in)
	if err != nil {
		return mcpcore.ErrorResult(err.Error()), nil
	}
	// PUT /connections/{id} drops source_id and destination_id, so a different
	// value would be reported as applied when it was not (#466).
	if req.SourceID != nil || req.DestinationID != nil {
		current, err := client.GetConnection(ctx, id)
		if err != nil {
			return mcpcore.ErrorResult(mcpcore.TranslateAPIError(err)), nil
		}
		if err := hookdeck.CheckConnectionSidesUnchanged(current, derefString(req.SourceID), "", derefString(req.DestinationID), ""); err != nil {
			return mcpcore.ErrorResult(err.Error()), nil
		}
		// Equal to the stored value: nothing to send.
		req.SourceID, req.DestinationID = nil, nil
	}
	conn, err := client.UpdateConnection(ctx, id, req)
	if err != nil {
		return mcpcore.ErrorResult(mcpcore.TranslateAPIError(err)), nil
	}
	return mcpcore.JSONResultEnvelopeForClient(conn, client)
}

func connectionsDelete(ctx context.Context, client *hookdeck.Client, in mcpcore.Input) (*mcpsdk.CallToolResult, error) {
	id, err := connectionIDFromInput(ctx, client, in, "delete")
	if err != nil {
		return mcpcore.ErrorResult(err.Error()), nil
	}
	if err := client.DeleteConnection(ctx, id); err != nil {
		return mcpcore.ErrorResult(mcpcore.TranslateAPIError(err)), nil
	}
	return mcpcore.JSONResultEnvelopeForClient(map[string]string{
		"connection_id": id,
		"status":        "deleted",
	}, client)
}

func connectionsSetEnabled(ctx context.Context, client *hookdeck.Client, in mcpcore.Input, action string) (*mcpsdk.CallToolResult, error) {
	id, err := connectionIDFromInput(ctx, client, in, action)
	if err != nil {
		return mcpcore.ErrorResult(err.Error()), nil
	}
	call := client.EnableConnection
	if action == "disable" {
		call = client.DisableConnection
	}
	conn, err := call(ctx, id)
	if err != nil {
		return mcpcore.ErrorResult(mcpcore.TranslateAPIError(err)), nil
	}
	return mcpcore.JSONResultEnvelopeForClient(conn, client)
}

// connectionIDFromInput resolves the id argument, which may be a name, for the
// actions that address one existing connection.
func connectionIDFromInput(ctx context.Context, client *hookdeck.Client, in mcpcore.Input, action string) (string, error) {
	idOrName := connectionRef(in)
	if idOrName == "" {
		return "", fmt.Errorf("id or name is required for the %s action", action)
	}
	return resolveMCPConnectionID(ctx, client, idOrName)
}

// connectionRef reads whichever of id or name the caller used.
//
// id accepts a name, and the error says "id or name is required", but only id
// was ever read — so a caller who passed name was told the thing they had just
// passed was required. name is a declared property, which makes reaching for it
// the obvious mistake.
func connectionRef(in mcpcore.Input) string {
	if id := in.String("id"); id != "" {
		return id
	}
	return in.String("name")
}

func connectionsList(ctx context.Context, client *hookdeck.Client, in mcpcore.Input) (*mcpsdk.CallToolResult, error) {
	params := make(map[string]string)
	mcpcore.SetIfNonEmpty(params, "name", in.String("name"))
	mcpcore.SetIfNonEmpty(params, "source_id", in.String("source_id"))
	mcpcore.SetIfNonEmpty(params, "destination_id", in.String("destination_id"))
	mcpcore.SetInt(params, "limit", in.Int("limit", 0))
	mcpcore.SetIfNonEmpty(params, "next", in.String("next"))
	mcpcore.SetIfNonEmpty(params, "prev", in.String("prev"))

	disabled, err := in.BoolOrStringE("disabled")
	if err != nil {
		return mcpcore.ErrorResult(err.Error()), nil
	}
	// Only true is expressible. The endpoint filters on the presence of
	// disabled_at, so disabled_at[any] selects disabled connections whatever
	// value it is given — false returns the disabled ones too — and
	// disabled_at[is_null]=true returns everything. Verified against the API
	// with a disabled connection present.
	//
	// So disabled:false is refused rather than dropped. Accepting it returned
	// every connection as though it had been filtered to the enabled ones,
	// which is the wrong answer that reads like a right one; sending it anyway
	// returns exactly the opposite of what was asked for.
	if disabled != nil {
		if !*disabled {
			return mcpcore.ErrorResult(
				"disabled: false is not supported — the API can only filter to disabled connections, " +
					"not to enabled ones. Omit disabled to list every connection, and read disabled_at " +
					"on each result to tell them apart."), nil
		}
		params["disabled_at[any]"] = "true"
	}

	result, err := client.ListConnections(ctx, params)
	if err != nil {
		return mcpcore.ErrorResult(mcpcore.TranslateAPIError(err)), nil
	}
	return mcpcore.JSONResultEnvelopeForClient(result, client)
}

func connectionsGet(ctx context.Context, client *hookdeck.Client, in mcpcore.Input) (*mcpsdk.CallToolResult, error) {
	idOrName := connectionRef(in)
	if idOrName == "" {
		return mcpcore.ErrorResult("id or name is required for the get action"), nil
	}
	id, err := resolveMCPConnectionID(ctx, client, idOrName)
	if err != nil {
		return mcpcore.ErrorResult(err.Error()), nil
	}
	conn, err := client.GetConnection(ctx, id)
	if err != nil {
		return mcpcore.ErrorResult(mcpcore.TranslateAPIError(err)), nil
	}
	return mcpcore.JSONResultEnvelopeForClient(conn, client)
}

func connectionsPause(ctx context.Context, client *hookdeck.Client, in mcpcore.Input) (*mcpsdk.CallToolResult, error) {
	idOrName := connectionRef(in)
	if idOrName == "" {
		return mcpcore.ErrorResult("id or name is required for the pause action"), nil
	}
	id, err := resolveMCPConnectionID(ctx, client, idOrName)
	if err != nil {
		return mcpcore.ErrorResult(err.Error()), nil
	}
	conn, err := client.PauseConnection(ctx, id)
	if err != nil {
		return mcpcore.ErrorResult(mcpcore.TranslateAPIError(err)), nil
	}
	return mcpcore.JSONResultEnvelopeForClient(conn, client)
}

func connectionsUnpause(ctx context.Context, client *hookdeck.Client, in mcpcore.Input) (*mcpsdk.CallToolResult, error) {
	idOrName := connectionRef(in)
	if idOrName == "" {
		return mcpcore.ErrorResult("id or name is required for the unpause action"), nil
	}
	id, err := resolveMCPConnectionID(ctx, client, idOrName)
	if err != nil {
		return mcpcore.ErrorResult(err.Error()), nil
	}
	conn, err := client.UnpauseConnection(ctx, id)
	if err != nil {
		return mcpcore.ErrorResult(mcpcore.TranslateAPIError(err)), nil
	}
	return mcpcore.JSONResultEnvelopeForClient(conn, client)
}

// resolveMCPConnectionID resolves a connection ID or name to an ID.
// If the value looks like an ID (starts with conn_ or web_), it is returned as-is after
// verifying it exists; otherwise a name lookup is performed.
func resolveMCPConnectionID(ctx context.Context, client *hookdeck.Client, idOrName string) (string, error) {
	if strings.HasPrefix(idOrName, "conn_") || strings.HasPrefix(idOrName, "web_") {
		_, err := client.GetConnection(ctx, idOrName)
		if err == nil {
			return idOrName, nil
		}
		if !hookdeck.IsNotFoundError(err) {
			return "", errors.New(mcpcore.TranslateAPIError(err))
		}
	}

	params := map[string]string{"name": idOrName}
	result, err := client.ListConnections(ctx, params)
	if err != nil {
		return "", errors.New(mcpcore.TranslateAPIError(err))
	}
	if result.Pagination.Limit == 0 || len(result.Models) == 0 {
		return "", fmt.Errorf("connection not found: '%s'", idOrName)
	}
	if len(result.Models) > 1 {
		return "", fmt.Errorf("multiple connections found with name '%s', please use the connection ID instead", idOrName)
	}
	return result.Models[0].ID, nil
}
