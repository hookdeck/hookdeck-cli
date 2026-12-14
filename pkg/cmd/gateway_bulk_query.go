package cmd

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hookdeck/hookdeck-cli/pkg/hookdeck"
)

// bulkFilters is a family's filter flags: what is registered on the command and
// how the values that were set come back, keyed the way the list route spells
// them. eventFilters and requestFilters are the same structs the list commands
// use; ignoredEventFilters has no list command, so it is defined here.
type bulkFilters interface {
	addFlags(cmd *cobra.Command)
	params() (map[string]string, error)
}

// ignoredEventFilters are the three filters the ignored-events bulk retry
// declares. They are named for the API's fields rather than for a list command,
// because no `gateway ... list` command lists ignored events across requests.
type ignoredEventFilters struct {
	cause            string
	connectionID     string
	transformationID string
}

func (f *ignoredEventFilters) addFlags(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&f.cause, "cause", "", "Filter by the cause the event was ignored (DISABLED, FILTERED, TRANSFORMATION_FAILED, CLI_DISCONNECTED)")
	fl.StringVar(&f.connectionID, "connection-id", "", "Filter by connection ID")
	fl.StringVar(&f.transformationID, "transformation-id", "", "Filter by transformation ID. Only applies to the cause TRANSFORMATION_FAILED")
}

func (f *ignoredEventFilters) params() (map[string]string, error) {
	p := filterParams{}
	p.set("cause", f.cause)
	p.set("webhook_id", f.connectionID)
	p.set("transformation_id", f.transformationID)
	return p, nil
}

// Fields the bulk body reads as a whole number or a boolean. The fields that
// take a comma-separated list are the ones the list commands split
// (hookdeck.IsListValuedParam), so both sides agree on which those are. The list
// commands pass every value to the API as the string the user typed, which a
// query string can carry. A JSON body cannot: "attempts":"3" or "id":"a,b" is
// not the filter the list command ran, so the types are restored here.
var (
	// bulkIntFields are whole numbers. The ones that also accept a list are in
	// bulkIntListFields.
	bulkIntFields = map[string]bool{
		"attempts": true, "response_status": true, "events_count": true,
		"ignored_count": true, "cli_events_count": true,
	}
	bulkIntListFields = map[string]bool{
		"response_status": true, "events_count": true,
		"ignored_count": true, "cli_events_count": true,
	}
	bulkBoolFields = map[string]bool{"verified": true}
	// bulkJSONFields are filters typed as a JSON object.
	bulkJSONFields = map[string]bool{"headers": true, "body": true, "parsed_query": true}
)

var rangeKeyPattern = regexp.MustCompile(`^([a-z_]+)\[([a-z]+)\]$`)

// bulkQueryFromParams turns the flat params a list command would send into the
// query object a bulk operation takes.
//
// It is the one place the two shapes meet, so it is the place "bulk filters
// equal list filters" is decided: the keys and values are the list command's,
// and only the representation changes. created_at[gte]=X becomes
// created_at:{gte:X}; a comma-separated list becomes an array; a number or a
// boolean is typed.
func bulkQueryFromParams(params map[string]string) (map[string]interface{}, error) {
	query := make(map[string]interface{}, len(params))
	for key, value := range params {
		m := rangeKeyPattern.FindStringSubmatch(key)
		// A blank value is not a filter. Reject it here rather than send it:
		// it would otherwise count as "a filter was given" and defeat the
		// no-filter guard in create.
		if strings.TrimSpace(value) == "" {
			return nil, fmt.Errorf("--%s has no value: %q is blank", flagNameForKey(key), value)
		}
		if m != nil {
			field, op := m[1], m[2]
			nested, _ := query[field].(map[string]interface{})
			if nested == nil {
				nested = map[string]interface{}{}
				query[field] = nested
			}
			nested[op] = value
			continue
		}
		v, err := bulkFilterValue(key, value)
		if err != nil {
			return nil, err
		}
		query[key] = v
	}
	return query, nil
}

func bulkFilterValue(key, value string) (interface{}, error) {
	switch {
	case bulkJSONFields[key]:
		// The API reads an empty object as "no filter" and plans the whole
		// project, so it must not count as a filter here.
		var obj map[string]interface{}
		if json.Unmarshal([]byte(value), &obj) == nil && obj != nil && len(obj) == 0 {
			return nil, fmt.Errorf("--%s has no values: %q is an empty object, which matches everything", flagNameForField(key), value)
		}
		return value, nil
	case bulkBoolFields[key]:
		b, err := strconv.ParseBool(value)
		if err != nil {
			return nil, fmt.Errorf("--%s must be true or false, got %q", flagNameForField(key), value)
		}
		return b, nil
	case bulkIntFields[key]:
		parts := splitFilterList(value)
		if len(parts) > 1 && !bulkIntListFields[key] {
			return nil, fmt.Errorf("--%s takes one whole number, got %q", flagNameForField(key), value)
		}
		if len(parts) == 0 {
			return nil, fmt.Errorf("--%s has no values: %q holds only separators or blanks", flagNameForField(key), value)
		}
		nums := make([]interface{}, 0, len(parts))
		for _, part := range parts {
			n, err := strconv.Atoi(part)
			if err != nil {
				return nil, fmt.Errorf("--%s must be a whole number, got %q", flagNameForField(key), part)
			}
			nums = append(nums, float64(n))
		}
		return collapseSingle(nums), nil
	case hookdeck.IsListValuedParam(key):
		parts := splitFilterList(value)
		if len(parts) == 0 {
			return nil, fmt.Errorf("--%s has no values: %q holds only separators or blanks", flagNameForField(key), value)
		}
		items := make([]interface{}, len(parts))
		for i, p := range parts {
			items[i] = p
		}
		return collapseSingle(items), nil
	default:
		return value, nil
	}
}

func splitFilterList(value string) []string {
	var out []string
	for _, p := range strings.Split(value, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// collapseSingle sends one value as itself rather than as a one-element list,
// which is what the list command sends for it.
func collapseSingle(items []interface{}) interface{} {
	if len(items) == 1 {
		return items[0]
	}
	return items
}

// flagNameForField is the flag a field was typed as, for error messages.
func flagNameForField(field string) string {
	if field == "webhook_id" {
		return "connection-id"
	}
	return strings.ReplaceAll(field, "_", "-")
}

// flagNameForKey is the flag a filter key was typed as, including the range
// keys (created_at[gte] is --created-after; successful_at[lte] is
// --successful-at-before). created_at is the one field whose flag drops the
// "-at".
func flagNameForKey(key string) string {
	m := rangeKeyPattern.FindStringSubmatch(key)
	if m == nil {
		return flagNameForField(key)
	}
	field, op := m[1], m[2]
	suffix := map[string]string{"gte": "after", "lte": "before"}[op]
	if suffix == "" {
		return flagNameForField(field)
	}
	if field == "created_at" {
		return "created-" + suffix
	}
	return flagNameForField(field) + "-" + suffix
}

// describeBulkQuery renders the filters for the confirmation prompt, in the
// spelling a person typed them (connection_id, not webhook_id).
func describeBulkQuery(params map[string]string) string {
	parts := make([]string, 0, len(params))
	for k, v := range params {
		parts = append(parts, hookdeck.DimensionName(k)+"="+v)
	}
	sort.Strings(parts)
	if len(parts) == 0 {
		return "no filters"
	}
	return strings.Join(parts, ", ")
}
