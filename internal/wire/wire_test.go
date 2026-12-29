package wire

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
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

func FuzzExactInt(f *testing.F) {
	for _, n := range []int64{0, 1, -1, 9007199254740993, math.MinInt64, math.MaxInt64} {
		f.Add(n)
	}
	f.Fuzz(func(t *testing.T, n int64) {
		digits := strconv.FormatInt(n, 10)
		for _, value := range []string{digits, digits + ".0", strconv.Quote(digits + "0e-1")} {
			var parsed Int
			require.NoError(t, json.Unmarshal([]byte(value), &parsed))
			require.EqualValues(t, n, parsed)
		}
		var invalid Int
		require.Error(t, json.Unmarshal([]byte(digits+".1"), &invalid))
	})
}

func TestIntExact(t *testing.T) {
	t.Parallel()
	for _, s := range []string{`"NaN"`, `"Inf"`, `"-Inf"`, "1.2", "1.0000000000000000000001", "1e-9", "1e99999999", "9223372036854775808", "-9223372036854775809", `"1/2"`, `"0x10"`, `"1e"`, `"1..0"`} {
		var n Int
		assert.Error(t, json.Unmarshal([]byte(s), &n), s)
	}
	for s, want := range map[string]Int{"1.5e3": 1500, "-1.20e1": -12, "120e-1": 12, "0.000": 0, "9223372036854775807.0": 9223372036854775807, "-9223372036854775808": -9223372036854775808, "9007199254740993.0": 9007199254740993} {
		var n Int
		require.NoError(t, json.Unmarshal([]byte(s), &n), s)
		assert.Equal(t, want, n, s)
	}
}

func TestMentionsToleratesMixedEntries(t *testing.T) {
	t.Parallel()

	var m Message
	require.NoError(t, json.Unmarshal([]byte(`{"raw":{"decoded":{"atUser":[{"x":1},"8",71]}}}`), &m))
	users, all := m.Raw.Decoded.Mentions()
	assert.Equal(t, []string{"8", "71"}, users)
	assert.False(t, all)
}

func TestNewRequestID(t *testing.T) {
	t.Parallel()

	id := NewRequestID(CmdSend)
	assert.Regexp(t, regexp.MustCompile(`^send_msg_\d{13}_[0-9a-f]{8}$`), id)
	assert.NotEqual(t, id, NewRequestID(CmdSend))
}

func TestPushedMetadata(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		raw     string
		revoked bool
		uid     string
	}{
		{`{"push":{"Msg":{"msgUid":9007199254740993,"msgType":"31"}}}`, true, "9007199254740993"},
		{`{"push":{"Msg":{"msgUid":{},"msgType":20}}}`, true, ""},
		{`{"push":{"Msg":{"msgUid":"old","msgType":0}}}`, false, "old"},
		{`{"push":"opaque"}`, false, ""},
		{`{}`, false, ""},
	} {
		var m Message
		require.NoError(t, json.Unmarshal([]byte(`{"raw":`+tc.raw+`}`), &m))
		p := m.Pushed()
		assert.Equal(t, tc.uid, string(p.MsgUID))
		assert.Equal(t, tc.revoked, IsRevoke(p.MsgType))
	}
}

func TestMalformedNativeArrays(t *testing.T) {
	t.Parallel()
	var m Message
	require.NoError(t, json.Unmarshal([]byte(`{"media":{},"raw":{"decoded":{"text":"unknown","atUser":[1,1,42,42,null]}}}`), &m))
	assert.Empty(t, m.Media)
	assert.Empty(t, m.Raw.Decoded.Text)
	users, all := m.Raw.Decoded.Mentions()
	assert.Equal(t, []string{"42"}, users)
	assert.True(t, all)
}
