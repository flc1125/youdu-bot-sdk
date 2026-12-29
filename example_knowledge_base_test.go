package youdubot_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"time"

	youdubot "github.com/flc1125/youdu-bot-sdk"
	"github.com/flc1125/youdu-bot-sdk/kb"
)

// Answer /handbook in direct chats. The bot needs kb:read and YOUDU_DOC_ID
// must identify a document the sender can read.
func ExampleIncoming_KB() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	client, err := youdubot.New(
		os.Getenv("YOUDU_HOST"),
		os.Getenv("YOUDU_BOT_ID"),
		os.Getenv("YOUDU_BOT_SECRET"),
		youdubot.WithStartupTimeout(45*time.Second),
	)
	if err != nil {
		slog.Error("invalid config", "error", err)
		return
	}
	client.OnMessage(handbook(os.Getenv("YOUDU_DOC_ID")))
	if err := client.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("bot stopped", "error", err)
	}
}

func handbook(docID string) func(context.Context, *youdubot.Incoming) error {
	return func(ctx context.Context, in *youdubot.Incoming) error {
		if in.Chat.Type != youdubot.ChatSingle || in.Text != "/handbook" {
			return nil
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		// The reader has the access of the message's sender, not the bot's.
		doc, err := in.KB().ReadDocument(ctx, docID)
		if err != nil {
			return err
		}
		return in.Reply(ctx, youdubot.Text(doc.Title))
	}
}

// Search the listing until a match is found. An error leaves the search
// incomplete, so return it instead of reporting that nothing matched.
func findDocumentTitle(ctx context.Context, reader *kb.Reader, wikiID, docID string) (string, bool, error) {
	for doc, err := range reader.Documents(ctx, wikiID) {
		if err != nil {
			return "", false, err
		}
		if doc.ID == docID {
			return doc.Title, true, nil
		}
	}
	return "", false, nil
}
