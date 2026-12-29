//go:build integration

package youdubot_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
	"github.com/flc1125/youdu-bot-sdk/im"
)

// Live reads require explicit opt-in for each scope. No content is logged.
func liveReadClient(t *testing.T, scope string) (*youdubot.Client, bool) {
	t.Helper()
	mode := os.Getenv(scope)
	if mode == "" {
		t.Skipf("set %s to allow or deny for an authorized test bot", scope)
	}
	require.Contains(t, []string{"allow", "deny"}, mode)
	client, err := youdubot.New(liveValue(t, "YOUDU_HOST"), liveValue(t, "YOUDU_BOT_ID"), liveValue(t, "YOUDU_BOT_SECRET"))
	require.NoError(t, err)
	return client, mode == "allow"
}

func liveValue(t *testing.T, name string) string {
	t.Helper()
	value := os.Getenv(name)
	if value == "" {
		t.Fatalf("%s is required", name)
	}
	return value
}

func expectDenied(t *testing.T, err error) {
	t.Helper()
	var denied *youdubot.QueryError
	require.ErrorAs(t, err, &denied)
	require.Equal(t, youdubot.CodeAccessDenied, denied.Code)
	t.Logf("read denied with HTTP %d and code %d", denied.HTTPStatus, denied.Code)
}

func TestLiveIMRead(t *testing.T) {
	client, allow := liveReadClient(t, "YOUDU_TEST_IM")
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	page, err := client.ListSessions(ctx, im.SessionQuery{Limit: 1})
	if !allow {
		expectDenied(t, err)
		return
	}
	require.NoError(t, err)
	messages, err := client.ListMessages(ctx, im.MessageQuery{SessionID: liveValue(t, "YOUDU_TEST_SESSION_ID"), Limit: 1})
	require.NoError(t, err)
	t.Logf("sessions=%d messages=%d", len(page.Sessions), len(messages.Messages))
}

func TestLiveKBRead(t *testing.T) {
	client, allow := liveReadClient(t, "YOUDU_TEST_KB")
	sender := liveValue(t, "YOUDU_TEST_SENDER_GID")
	docID := liveValue(t, "YOUDU_TEST_DOC_ID")
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	incoming := make(chan *youdubot.Incoming, 1)
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = client.Run(ctx, youdubot.Handlers{Message: func(_ context.Context, in *youdubot.Incoming) {
			peer, direct := in.DirectPeer()
			if direct && peer == sender && in.Message.Text == "/sdk-kb-read-test" {
				select {
				case incoming <- in:
				default:
				}
			}
		}})
	}()
	defer func() { cancel(); <-done }()
	require.NoError(t, client.WaitReady(ctx))
	t.Log("waiting for the designated sender's direct /sdk-kb-read-test message")
	var in *youdubot.Incoming
	select {
	case in = <-incoming:
	case <-done:
		t.Fatalf("bot stopped before callback: %v", runErr)
	case <-ctx.Done():
		t.Fatal("no test callback received")
	}
	reader, err := in.KnowledgeBase()
	require.NoError(t, err)
	doc, err := reader.ReadDocument(ctx, docID)
	if !allow {
		expectDenied(t, err)
		require.True(t, doc.Markdown == "" && len(doc.Raw) == 0)
		return
	}
	require.NoError(t, err)
	wikis, err := reader.ListWikis(ctx)
	require.NoError(t, err)
	docs, err := reader.ListDocuments(ctx, liveValue(t, "YOUDU_TEST_WIKI_ID"))
	require.NoError(t, err)
	versions, err := reader.ListVersions(ctx, docID)
	require.NoError(t, err)
	previous, err := reader.ReadVersion(ctx, docID, liveValue(t, "YOUDU_TEST_VERSION_ID"))
	require.NoError(t, err)
	t.Logf("spaces=%d documents=%d versions=%d revision differs=%t", len(wikis), len(docs), len(versions), doc.Markdown != previous.Markdown)
}
