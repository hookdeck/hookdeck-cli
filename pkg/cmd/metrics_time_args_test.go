package cmd

import (
	"io"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
)

// TestMetricsTimeArgsAreValidated covers values the API either rejects with its
// own regex in the message or silently answers as if the range were forwards.
func TestMetricsTimeArgsAreValidated(t *testing.T) {
	commands := map[string]func() *cobra.Command{
		"events":          func() *cobra.Command { return newMetricsEventsCmd().cmd },
		"requests":        func() *cobra.Command { return newMetricsRequestsCmd().cmd },
		"attempts":        func() *cobra.Command { return newMetricsAttemptsCmd().cmd },
		"transformations": func() *cobra.Command { return newMetricsTransformationsCmd().cmd },
	}
	const day1, day2 = "2026-09-14T00:00:00Z", "2026-09-15T00:00:00Z"
	cases := []struct {
		name, start, end, granularity, want string
	}{
		{"unknown unit", day1, day2, "3x", "invalid --granularity"},
		{"no number", day1, day2, "abc", "invalid --granularity"},
		{"no unit", day1, day2, "1", "invalid --granularity"},
		{"negative", day1, day2, "-1h", "invalid --granularity"},
		{"zero", day1, day2, "0h", "invalid --granularity"},
		{"reversed range", day2, day1, "1h", "--start must not be after --end"},
		{"reversed across offsets", "2026-09-14T01:00:00Z", "2026-09-14T02:00:00+02:00", "", "--start must not be after --end"},
	}

	for command, newCmd := range commands {
		for _, tc := range cases {
			t.Run(command+" "+tc.name, func(t *testing.T) {
				cmd := newCmd()
				cmd.SetOut(io.Discard)
				cmd.SetErr(io.Discard)
				args := []string{"--start", tc.start, "--end", tc.end, "--measures", "count"}
				if tc.granularity != "" {
					args = append(args, "--granularity="+tc.granularity)
				}
				cmd.SetArgs(args)

				assert.ErrorContains(t, cmd.Execute(), tc.want)
			})
		}
	}
}

func TestMetricsTimeArgsAcceptValidValues(t *testing.T) {
	for _, granularity := range []string{"", "1s", "5m", "1h", "1d", "1w", "1M", "15m"} {
		f := &metricsCommonFlags{start: "2026-09-14T00:00:00Z", end: "2026-09-15T00:00:00Z", granularity: granularity}
		assert.NoError(t, validateMetricsTimeArgs(f), granularity)
	}
	// Values that don't parse as RFC 3339 are left for the API to judge.
	assert.NoError(t, validateMetricsTimeArgs(&metricsCommonFlags{start: "2026-09-15", end: "2026-09-14"}))
}
