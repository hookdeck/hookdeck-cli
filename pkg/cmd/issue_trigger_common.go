package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

// issueTriggerTypes are the values of the API's IssueType enum. The type decides
// which config flags are valid, so it is checked here rather than left to the
// API: a flag cannot be mapped to a config field without knowing the type.
var issueTriggerTypes = []hookdeck.IssueType{
	hookdeck.IssueTypeDelivery,
	hookdeck.IssueTypeTransformation,
	hookdeck.IssueTypeBackpressure,
	hookdeck.IssueTypeRequest,
}

// issueTriggerConfigFlagTypes maps each type-specific config flag to the issue
// trigger type that owns it. It is the single source for both flag mapping and
// the "flag does not belong to this type" error.
var issueTriggerConfigFlagTypes = map[string]hookdeck.IssueType{
	"strategy":                  hookdeck.IssueTypeDelivery,
	"connections":               hookdeck.IssueTypeDelivery,
	"log-level":                 hookdeck.IssueTypeTransformation,
	"transformations":           hookdeck.IssueTypeTransformation,
	"delay":                     hookdeck.IssueTypeBackpressure,
	"destinations":              hookdeck.IssueTypeBackpressure,
	"rejection-causes":          hookdeck.IssueTypeRequest,
	"excluded-rejection-causes": hookdeck.IssueTypeRequest,
	"sources":                   hookdeck.IssueTypeRequest,
}

// issueTriggerFlags holds the flags shared by create, upsert and update: one set
// of type-specific config flags and one set of notification-channel flags.
type issueTriggerFlags struct {
	// Delivery
	strategy    string
	connections string
	// Transformation
	logLevel        string
	transformations string
	// Backpressure
	delay        int
	destinations string
	// Request
	rejectionCauses         string
	excludedRejectionCauses string
	sources                 string

	// Channels
	email                  bool
	emailMembers           string
	slackChannel           string
	teamsChannel           string
	discordChannelName     string
	discordChannelID       string
	pagerduty              bool
	opsgenie               bool
	betteruptimePolicyID   string
	betteruptimePolicyName string
	incidentio             bool
	incidentioSeverityID   string
	incidentioSeverityName string
	sentryProjectID        string
	sentryProjectSlug      string
	sentryProjectName      string
}

// addIssueTriggerFlags registers the config and channel flags on cmd.
func (f *issueTriggerFlags) addFlags(cmd *cobra.Command) {
	fl := cmd.Flags()

	fl.StringVar(&f.strategy, "strategy", "", "Delivery: when to open the issue (first_attempt, final_attempt)")
	fl.StringVar(&f.connections, "connections", "", "Delivery: connections to watch, as one name pattern (* wildcard, !-prefix to exclude) or comma-separated connection IDs")
	fl.StringVar(&f.logLevel, "log-level", "", "Transformation: minimum log level that opens an issue (debug, info, warn, error, fatal)")
	fl.StringVar(&f.transformations, "transformations", "", "Transformation: transformations to watch, as one name pattern or comma-separated transformation IDs")
	fl.IntVar(&f.delay, "delay", 0, "Backpressure: delay in milliseconds that opens an issue (60000 to 86400000)")
	fl.StringVar(&f.destinations, "destinations", "", "Backpressure: destinations to watch, as one name pattern or comma-separated destination IDs")
	fl.StringVar(&f.rejectionCauses, "rejection-causes", "", "Request: rejection causes to match, * for all or a comma-separated list (e.g. VERIFICATION_FAILED,NO_CONNECTION)")
	fl.StringVar(&f.excludedRejectionCauses, "excluded-rejection-causes", "", "Request: comma-separated rejection causes to exclude (requires --rejection-causes '*'); empty clears them on update")
	fl.StringVar(&f.sources, "sources", "", "Request: sources to watch, as one name pattern or comma-separated source IDs")

	fl.BoolVar(&f.email, "email", false, "Notify by email (all eligible members unless --email-members is set)")
	fl.StringVar(&f.emailMembers, "email-members", "", "Email only these organization members (comma-separated emails); implies --email")
	fl.StringVar(&f.slackChannel, "slack-channel", "", "Notify a Slack channel, e.g. \"#alerts\"")
	fl.StringVar(&f.teamsChannel, "teams-channel", "", "Notify a Microsoft Teams channel by name")
	fl.StringVar(&f.discordChannelName, "discord-channel-name", "", "Notify a Discord channel (with --discord-channel-id)")
	fl.StringVar(&f.discordChannelID, "discord-channel-id", "", "Discord channel ID (with --discord-channel-name)")
	fl.BoolVar(&f.pagerduty, "pagerduty", false, "Notify PagerDuty")
	fl.BoolVar(&f.opsgenie, "opsgenie", false, "Notify Opsgenie")
	fl.StringVar(&f.betteruptimePolicyID, "betteruptime-policy-id", "", "Notify Better Uptime: escalation policy ID (with --betteruptime-policy-name)")
	fl.StringVar(&f.betteruptimePolicyName, "betteruptime-policy-name", "", "Notify Better Uptime: escalation policy name (with --betteruptime-policy-id)")
	fl.BoolVar(&f.incidentio, "incidentio", false, "Notify incident.io")
	fl.StringVar(&f.incidentioSeverityID, "incidentio-severity-id", "", "incident.io severity ID; implies --incidentio")
	fl.StringVar(&f.incidentioSeverityName, "incidentio-severity-name", "", "incident.io severity name; implies --incidentio")
	fl.StringVar(&f.sentryProjectID, "sentry-project-id", "", "Notify Sentry: project ID")
	fl.StringVar(&f.sentryProjectSlug, "sentry-project-slug", "", "Sentry project slug (with --sentry-project-id)")
	fl.StringVar(&f.sentryProjectName, "sentry-project-name", "", "Sentry project name (with --sentry-project-id)")
}

// configFlagsSet returns the names of the config flags the user passed.
func (f *issueTriggerFlags) configFlagsSet(cmd *cobra.Command) []string {
	var set []string
	for name := range issueTriggerConfigFlagTypes {
		if cmd.Flags().Changed(name) {
			set = append(set, name)
		}
	}
	sort.Strings(set)
	return set
}

// parseIssueTriggerType validates --type against the API's enum.
func parseIssueTriggerType(raw string) (hookdeck.IssueType, error) {
	t := hookdeck.IssueType(strings.ToLower(strings.TrimSpace(raw)))
	for _, valid := range issueTriggerTypes {
		if t == valid {
			return t, nil
		}
	}
	names := make([]string, len(issueTriggerTypes))
	for i, v := range issueTriggerTypes {
		names[i] = string(v)
	}
	return "", fmt.Errorf("invalid --type %q; must be one of: %s", raw, strings.Join(names, ", "))
}

// buildConfigs maps the config flags the user set to the API's configs object
// for the given type. Only the fields the user set are included: create sends
// them as they are and lets the API report what is missing, and update merges
// them over the trigger's stored configs.
//
// A flag that belongs to a different type is an error rather than being
// ignored, because a silently dropped --strategy on a transformation trigger
// would create a trigger that does not do what the command line said.
func (f *issueTriggerFlags) buildConfigs(cmd *cobra.Command, typ hookdeck.IssueType) (map[string]interface{}, error) {
	for _, name := range f.configFlagsSet(cmd) {
		if owner := issueTriggerConfigFlagTypes[name]; owner != typ {
			return nil, fmt.Errorf("--%s applies to %s issue triggers, not %s", name, owner, typ)
		}
	}

	changed := cmd.Flags().Changed
	configs := map[string]interface{}{}

	switch typ {
	case hookdeck.IssueTypeDelivery:
		if changed("strategy") {
			configs["strategy"] = f.strategy
		}
		if changed("connections") {
			v, err := parseIssueTriggerSelector("--connections", f.connections, "web_", "conn_")
			if err != nil {
				return nil, err
			}
			configs["connections"] = v
		}
	case hookdeck.IssueTypeTransformation:
		if changed("log-level") {
			configs["log_level"] = f.logLevel
		}
		if changed("transformations") {
			v, err := parseIssueTriggerSelector("--transformations", f.transformations, "trs_")
			if err != nil {
				return nil, err
			}
			configs["transformations"] = v
		}
	case hookdeck.IssueTypeBackpressure:
		if changed("delay") {
			configs["delay"] = f.delay
		}
		if changed("destinations") {
			v, err := parseIssueTriggerSelector("--destinations", f.destinations, "des_")
			if err != nil {
				return nil, err
			}
			configs["destinations"] = v
		}
	case hookdeck.IssueTypeRequest:
		if changed("rejection-causes") {
			if strings.TrimSpace(f.rejectionCauses) == "*" {
				configs["rejection_causes"] = "*"
			} else {
				configs["rejection_causes"] = splitIssueTriggerList(f.rejectionCauses)
			}
		}
		// An empty list is not sent: the API takes the field as an optional
		// array, and on update an empty value means "clear the stored
		// exclusions", which the update command handles.
		if changed("excluded-rejection-causes") {
			if list := splitIssueTriggerList(f.excludedRejectionCauses); len(list) > 0 {
				configs["excluded_rejection_causes"] = list
			}
		}
		if changed("sources") {
			v, err := parseIssueTriggerSelector("--sources", f.sources, "src_")
			if err != nil {
				return nil, err
			}
			configs["sources"] = v
		}
	}

	return configs, nil
}

// parseIssueTriggerSelector turns a selector flag into the API's
// string-or-array union. The API reads a string as a name pattern and an array
// as resource IDs, so the shape carries meaning:
//
//   - one value that is not an ID is a name pattern, sent as a string; a value
//     containing a wildcard or a leading "!" is never an ID
//   - values that are all IDs (prefix plus ID characters) are sent as an array
//   - one ID is still sent as an array, because a lone string is matched against
//     names, and an ID never matches a name
//   - several values that are not all IDs are refused: a name pattern cannot be
//     a list, and guessing which half the user meant would watch the wrong set
func parseIssueTriggerSelector(flag, raw string, idPrefixes ...string) (interface{}, error) {
	parts := splitIssueTriggerList(raw)
	if len(parts) == 0 {
		return nil, fmt.Errorf("%s was empty", flag)
	}
	allIDs := true
	for _, p := range parts {
		if !looksLikeResourceID(p, idPrefixes) {
			allIDs = false
		}
	}
	switch {
	case allIDs:
		return parts, nil
	case len(parts) == 1:
		return parts[0], nil
	default:
		return nil, fmt.Errorf("%s takes either one name pattern or a list of IDs (%s...); %q mixes the two", flag, idPrefixes[0], raw)
	}
}

// looksLikeResourceID reports whether v is an ID of one of the given prefixes:
// the prefix followed by one or more ID characters. Matching on the prefix
// alone would read the name pattern "web_*" as an ID, because "*" is not an ID
// character, it is the pattern wildcard; "!" (exclusion) fails the same way.
// A name made only of ID characters, such as "web_prod", is indistinguishable
// from an ID and is read as one.
func looksLikeResourceID(v string, prefixes []string) bool {
	for _, prefix := range prefixes {
		rest, ok := strings.CutPrefix(v, prefix)
		if !ok || rest == "" {
			continue
		}
		valid := true
		for _, r := range rest {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
				valid = false
				break
			}
		}
		if valid {
			return true
		}
	}
	return false
}

func splitIssueTriggerList(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// buildChannels maps the channel flags to the API's channels object. An empty
// result means no channel flag was set.
func (f *issueTriggerFlags) buildChannels(cmd *cobra.Command) (map[string]interface{}, error) {
	changed := cmd.Flags().Changed
	channels := map[string]interface{}{}

	if f.email || changed("email-members") {
		email := map[string]interface{}{}
		if changed("email-members") {
			members := splitIssueTriggerList(f.emailMembers)
			if len(members) == 0 {
				return nil, fmt.Errorf("--email-members was empty; omit it to notify all eligible members")
			}
			email["member_emails"] = members
		}
		channels["email"] = email
	}
	if changed("slack-channel") {
		channels["slack"] = map[string]interface{}{"channel_name": f.slackChannel}
	}
	if changed("teams-channel") {
		channels["microsoft_teams"] = map[string]interface{}{"channel_name": f.teamsChannel}
	}
	if changed("discord-channel-name") || changed("discord-channel-id") {
		if f.discordChannelName == "" || f.discordChannelID == "" {
			return nil, fmt.Errorf("--discord-channel-name and --discord-channel-id must be given together")
		}
		channels["discord"] = map[string]interface{}{
			"channel_name": f.discordChannelName,
			"channel_id":   f.discordChannelID,
		}
	}
	if f.pagerduty {
		channels["pagerduty"] = map[string]interface{}{}
	}
	if f.opsgenie {
		channels["opsgenie"] = map[string]interface{}{}
	}
	if changed("betteruptime-policy-id") || changed("betteruptime-policy-name") {
		if f.betteruptimePolicyID == "" || f.betteruptimePolicyName == "" {
			return nil, fmt.Errorf("--betteruptime-policy-id and --betteruptime-policy-name must be given together")
		}
		channels["betteruptime"] = map[string]interface{}{
			"escalation_policy_id":   f.betteruptimePolicyID,
			"escalation_policy_name": f.betteruptimePolicyName,
		}
	}
	if f.incidentio || changed("incidentio-severity-id") || changed("incidentio-severity-name") {
		inc := map[string]interface{}{}
		if changed("incidentio-severity-id") {
			inc["severity_id"] = f.incidentioSeverityID
		}
		if changed("incidentio-severity-name") {
			inc["severity_name"] = f.incidentioSeverityName
		}
		channels["incidentio"] = inc
	}
	if changed("sentry-project-id") || changed("sentry-project-slug") || changed("sentry-project-name") {
		if f.sentryProjectID == "" {
			return nil, fmt.Errorf("--sentry-project-id is required for the Sentry channel")
		}
		sentry := map[string]interface{}{"project_id": f.sentryProjectID}
		if changed("sentry-project-slug") {
			sentry["project_slug"] = f.sentryProjectSlug
		}
		if changed("sentry-project-name") {
			sentry["project_name"] = f.sentryProjectName
		}
		channels["sentry"] = sentry
	}

	return channels, nil
}

// issueTriggerLabel is how a trigger is named in messages: its name when it has
// one, otherwise its type, because the name is optional in the API.
func issueTriggerLabel(t *hookdeck.IssueTrigger) string {
	if t.Name != nil && *t.Name != "" {
		return *t.Name
	}
	return "unnamed " + string(t.Type)
}

func issueTriggerStatus(t *hookdeck.IssueTrigger) string {
	if t.DisabledAt != nil {
		return "disabled"
	}
	return "enabled"
}

// formatIssueTriggerMap renders a configs or channels object on one line, keys
// sorted, values as compact JSON.
func formatIssueTriggerMap(m map[string]interface{}) string {
	if len(m) == 0 {
		return "(none)"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		b, _ := json.Marshal(m[k])
		parts = append(parts, k+"="+string(b))
	}
	return strings.Join(parts, " ")
}

func printIssueTrigger(t *hookdeck.IssueTrigger) {
	fmt.Printf("Issue trigger: %s (%s)\n", issueTriggerLabel(t), t.ID)
	fmt.Printf("  Type:     %s\n", t.Type)
	fmt.Printf("  Status:   %s\n", issueTriggerStatus(t))
	fmt.Printf("  Configs:  %s\n", formatIssueTriggerMap(t.Configs))
	fmt.Printf("  Channels: %s\n", formatIssueTriggerMap(t.Channels))
}

func printIssueTriggerJSON(v interface{}) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal to json: %w", err)
	}
	fmt.Println(string(b))
	return nil
}

// resolveIssueTriggerID accepts an ID (it_...) or a trigger name. An ID that
// does not exist falls through to a name lookup, as the other resources do,
// since a name can legitimately start with "it_".
func resolveIssueTriggerID(ctx context.Context, client *hookdeck.Client, nameOrID string) (string, error) {
	if strings.HasPrefix(nameOrID, "it_") {
		_, err := client.GetIssueTrigger(ctx, nameOrID)
		if err == nil {
			return nameOrID, nil
		}
		if !hookdeck.IsNotFoundError(err) {
			return "", err
		}
	}
	result, err := client.ListIssueTriggers(ctx, map[string]string{"name": nameOrID})
	if err != nil {
		return "", fmt.Errorf("failed to look up issue trigger by name '%s': %w", nameOrID, err)
	}
	// The name filter is not trusted to be an exact match, so check it here: a
	// disable or delete must never land on a trigger whose name merely resembles
	// the one typed.
	for i := range result.Models {
		if m := &result.Models[i]; m.Name != nil && *m.Name == nameOrID {
			return m.ID, nil
		}
	}
	return "", fmt.Errorf("no issue trigger found with name or ID '%s'", nameOrID)
}
