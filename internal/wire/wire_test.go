package wire

import (
	"encoding/json"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIDKeepsIntegerPrecision(t *testing.T) {
	t.Parallel()

	for input, want := range map[string]ID{
		`"abc"`:             "abc",
		`9007199254740993`:  "9007199254740993",
		`null`:              "",
		`"{group-session}"`: "{group-session}",
	} {
		var id ID
		require.NoError(t, json.Unmarshal([]byte(input), &id), input)
		assert.Equal(t, want, id, input)
	}
	var id ID
	assert.Error(t, json.Unmarshal([]byte(`{}`), &id))
}

func TestIntAcceptsNumericStrings(t *testing.T) {
	t.Parallel()

	for input, want := range map[string]Int{`42`: 42, `"42"`: 42, `""`: 0, `null`: 0, `1.5e3`: 1500} {
		var n Int
		require.NoError(t, json.Unmarshal([]byte(input), &n), input)
		assert.Equal(t, want, n, input)
	}
	var n Int
	assert.Error(t, json.Unmarshal([]byte(`"abc"`), &n))
}

func TestMentionsToleratesMixedEntries(t *testing.T) {
	t.Parallel()

	var m Message
	require.NoError(t, json.Unmarshal([]byte(`{"raw":{"decoded":{"atUser":[{"x":1},"8",71]}}}`), &m))
	assert.True(t, m.Mentions("71"))
	assert.True(t, m.Mentions("8"))
	assert.False(t, m.Mentions("9"))
	assert.False(t, m.Mentions(""))
}

func TestNewRequestID(t *testing.T) {
	t.Parallel()

	id := NewRequestID(CmdSend)
	assert.Regexp(t, regexp.MustCompile(`^send_msg_\d{13}_[0-9a-f]{8}$`), id)
	assert.NotEqual(t, id, NewRequestID(CmdSend))
}
