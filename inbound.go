package youdubot

import (
	"cmp"
	"encoding/json"
	"strings"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// The first source with valid IDs determines membership and order. Later
// representations of those same IDs can fill gaps in their metadata.
type attachments struct {
	nodes  []wire.Media
	index  map[wire.ID]int
	locked bool
	quoted map[wire.ID]bool
}

func (a *attachments) add(raw json.RawMessage, kind MediaKind) {
	if len(raw) == 0 {
		return
	}
	var node wire.Attachment
	if json.Unmarshal(raw, &node) != nil {
		return
	}
	id := cmp.Or(node.MediaID, node.ID)
	if id == "" || a.quoted[id] {
		return
	}
	a.merge(id, node.Media, kind)
}

func (a *attachments) merge(id wire.ID, node wire.Media, kind MediaKind) {
	i, ok := a.index[id]
	if !ok {
		if a.locked {
			return
		}
		if a.index == nil {
			a.index = make(map[wire.ID]int)
		}
		i = len(a.nodes)
		a.index[id] = i
		a.nodes = append(a.nodes, wire.Media{MediaID: id})
	}
	dst := &a.nodes[i]
	dst.Kind = cmp.Or(dst.Kind, node.Kind, string(kind))
	dst.Name = cmp.Or(dst.Name, node.Name)
	dst.Size = cmp.Or(dst.Size, node.Size)
	dst.Width = cmp.Or(dst.Width, node.Width)
	dst.Height = cmp.Or(dst.Height, node.Height)
	dst.Duration = cmp.Or(dst.Duration, node.Duration)
	dst.ContentType = cmp.Or(dst.ContentType, node.ContentType)
}

func (a *attachments) media(fallback string) []Media {
	if len(a.nodes) == 0 {
		return nil
	}
	out := make([]Media, len(a.nodes))
	for i, node := range a.nodes {
		kind := MediaKind(strings.ToLower(cmp.Or(node.Kind, fallback)))
		out[i] = mediaFromWire(node, kind)
	}
	return out
}

func (a *attachments) elements(nodes wire.Nodes) string {
	var text strings.Builder
	for _, raw := range nodes {
		var element wire.Element
		if json.Unmarshal(raw, &element) != nil {
			continue
		}
		text.WriteString(cmp.Or(element.Text, element.Emoji))
		a.add(element.Image, MediaImage)
		a.add(element.File, MediaFile)
		a.add(element.Audio, MediaAudio)
		a.add(element.Video, MediaVideo)
	}
	return text.String()
}

func inboundContent(body *wire.Message, quote *Quote) (string, []Media) {
	var a attachments
	var inline attachments
	text := inline.elements(body.Raw.Decoded.Text)
	// A reference may also appear in the normalized attachment list.
	// Keep it in both places only if the sender explicitly reused the ID.
	if quote != nil && len(quote.Media) > 0 {
		a.quoted = make(map[wire.ID]bool, len(quote.Media))
		for _, m := range quote.Media {
			id := wire.ID(m.ID)
			if _, ok := inline.index[id]; !ok {
				a.quoted[id] = true
			}
		}
	}
	for _, node := range body.Media {
		a.add(node, "")
	}
	a.locked = len(a.nodes) > 0
	a.add(body.Image, MediaImage)
	a.add(body.File, MediaFile)
	a.add(body.Audio, MediaAudio)
	a.add(body.Video, MediaVideo)
	if len(a.nodes) == 0 {
		a = inline
	} else {
		a.locked = true
		for _, node := range inline.nodes {
			a.merge(node.MediaID, node, "")
		}
	}
	if body.Text != nil && (body.Raw.Decoded.MsgType != "10" || text == "") {
		text = cmp.Or(body.Text.Content, text)
	}
	return text, a.media(string(body.MsgType))
}

func parseQuote(raw json.RawMessage) *Quote {
	var ref *wire.Reference
	if len(raw) == 0 || json.Unmarshal(raw, &ref) != nil || ref == nil {
		return nil
	}
	var a attachments
	text := a.elements(ref.Text)
	return &Quote{
		ID:     string(ref.MsgID),
		ChatID: string(ref.SessionID),
		Sender: Sender{UserID: string(ref.Sender), Name: ref.SenderName},
		Time:   fromMillis(ref.Time),
		Text:   text,
		Media:  a.media(""),
	}
}
