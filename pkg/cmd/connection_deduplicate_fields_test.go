package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeduplicateRuleFieldsTrimAndDropEmpty(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		wantInclude interface{}
		wantExclude interface{}
	}{
		{
			name:        "include fields trimmed and empty entries dropped",
			args:        []string{"--rule-deduplicate-window", "1000", "--rule-deduplicate-include-fields", " body.id , body.type ,, "},
			wantInclude: []string{"body.id", "body.type"},
		},
		{
			name:        "exclude fields trimmed and empty entries dropped",
			args:        []string{"--rule-deduplicate-window", "1000", "--rule-deduplicate-exclude-fields", " body.timestamp , headers.x-request-id , "},
			wantExclude: []string{"body.timestamp", "headers.x-request-id"},
		},
		{
			name:        "plain comma-separated fields preserved",
			args:        []string{"--rule-deduplicate-window", "1000", "--rule-deduplicate-include-fields", "body.id,body.type"},
			wantInclude: []string{"body.id", "body.type"},
		},
		{
			name:        "only whitespace and commas omitted",
			args:        []string{"--rule-deduplicate-window", "1000", "--rule-deduplicate-include-fields", " , , ", "--rule-deduplicate-exclude-fields", " , "},
			wantInclude: nil,
			wantExclude: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := parseRuleFlags(t, tt.args)
			rules, err := buildConnectionRules(f)
			require.NoError(t, err)
			require.Len(t, rules, 1)
			assert.Equal(t, "deduplicate", rules[0]["type"])
			assert.Equal(t, 1000, rules[0]["window"])
			assert.Equal(t, tt.wantInclude, rules[0]["include_fields"])
			assert.Equal(t, tt.wantExclude, rules[0]["exclude_fields"])
		})
	}
}
