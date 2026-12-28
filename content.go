package youdubot

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// Content is the body of an outgoing message passed to [Client.Send] or
// [Incoming.Reply]. Use [Text] for text or [Media] for a stored file.
type Content interface {
	outbound() (wire.Outbound, error)
}

var errInvalidUTF8 = errors.New("youdubot: invalid UTF-8 text")

// Text is the plain-text body of an outgoing message. It must be valid
// UTF-8 and contain at least one non-whitespace character.
type Text string

func (t Text) outbound() (wire.Outbound, error) {
	if !utf8.ValidString(string(t)) {
		return wire.Outbound{}, errInvalidUTF8
	}
	if strings.TrimSpace(string(t)) == "" {
		return wire.Outbound{}, errors.New("youdubot: text is empty")
	}
	return wire.Outbound{MsgType: "text", Text: &wire.Text{Content: string(t)}}, nil
}

func (m Media) outbound() (wire.Outbound, error) {
	if m.ID == "" {
		return wire.Outbound{}, errors.New("youdubot: media ID is required; upload the file first")
	}
	node := m.wire()
	out := wire.Outbound{MsgType: string(m.Kind)}
	switch m.Kind {
	case MediaImage:
		out.Image = &node
	case MediaFile:
		out.File = &node
	case MediaAudio:
		out.Audio = &node
	case MediaVideo:
		out.Video = &node
	default:
		return wire.Outbound{}, fmt.Errorf("youdubot: unknown media kind %q", m.Kind)
	}
	return out, nil
}
