package youdubot_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"time"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

// Answer /handbook in direct chats. The bot needs kb:read and YOUDU_DOC_ID
// must identify a document the sender can read.
func ExampleIncoming_KnowledgeBase() {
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
	docID := os.Getenv("YOUDU_DOC_ID")
	err = client.Run(ctx, youdubot.Handlers{
		Message: func(ctx context.Context, in *youdubot.Incoming) {
			if err := replyWithHandbookTitle(ctx, in, docID); err != nil {
				slog.WarnContext(ctx, "handbook request failed", "error", err)
			}
		},
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("bot stopped", "error", err)
	}
}

func replyWithHandbookTitle(ctx context.Context, in *youdubot.Incoming, docID string) error {
	m := in.Message
	if _, direct := in.DirectPeer(); !direct || !in.CanReply() || m.Type != youdubot.MessageText || m.Text != "/handbook" {
		return nil
	}
	// Keep this reader scoped to the original sender and this request.
	reader, err := in.KnowledgeBase()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	doc, err := reader.ReadDocument(ctx, docID)
	if err != nil {
		return err
	}
	_, err = in.Reply(ctx, youdubot.Text(doc.Title))
	return err
}

// Search the flat listing until a match is found. A failed page leaves
// the search incomplete, so propagate its error to the caller.
func findDocumentTitle(ctx context.Context, reader *youdubot.KnowledgeBase, wikiID, docID string) (string, bool, error) {
	for page, err := range reader.DocumentPages(ctx, wikiID) {
		if err != nil {
			return "", false, err
		}
		for _, doc := range page {
			if doc.ID == docID {
				return doc.Title, true, nil
			}
		}
	}
	return "", false, nil
}
