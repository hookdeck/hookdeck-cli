package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOutpostPublishResolveData_PreservesLargeIntegers(t *testing.T) {
	input := `{"id":1234567890123456789,"nested":{"snowflake":9007199254740993},"list":[1234567890123456789]}`
	pc := &outpostPublishCmd{data: input}

	payload, err := pc.resolveData()
	require.NoError(t, err)

	encoded, err := json.Marshal(payload)
	require.NoError(t, err)

	assert.Contains(t, string(encoded), `"id":1234567890123456789`)
	assert.Contains(t, string(encoded), `"snowflake":9007199254740993`)
	assert.Contains(t, string(encoded), `[1234567890123456789]`)
}

func TestOutpostPublishResolveData_FromFilePreservesLargeIntegers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "payload.json")
	require.NoError(t, os.WriteFile(path, []byte("{\"id\":1234567890123456789}\n"), 0o600))

	pc := &outpostPublishCmd{dataFile: path}
	payload, err := pc.resolveData()
	require.NoError(t, err)

	encoded, err := json.Marshal(payload)
	require.NoError(t, err)
	assert.Equal(t, `{"id":1234567890123456789}`, string(encoded))
}

func TestOutpostPublishResolveData_Validation(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		pc := &outpostPublishCmd{data: "   "}
		payload, err := pc.resolveData()
		require.NoError(t, err)
		assert.Nil(t, payload)
	})

	t.Run("trailing whitespace allowed", func(t *testing.T) {
		pc := &outpostPublishCmd{data: "{\"id\":1}  \n\t "}
		payload, err := pc.resolveData()
		require.NoError(t, err)
		assert.Equal(t, json.Number("1"), payload["id"])
	})

	for _, tc := range []struct {
		name string
		data string
	}{
		{name: "non-object array", data: `[1,2,3]`},
		{name: "trailing object", data: `{"id":1} {"id":2}`},
		{name: "trailing garbage", data: `{"id":1} trailing`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pc := &outpostPublishCmd{data: tc.data}
			_, err := pc.resolveData()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "the event payload must be a JSON object")
		})
	}
}
