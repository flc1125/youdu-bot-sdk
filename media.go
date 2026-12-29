package youdubot

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path/filepath"

	"github.com/flc1125/youdu-bot-sdk/internal/transport"
	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

// MediaKind identifies a category of media supported by Youdu.
type MediaKind string

const (
	// MediaImage identifies an image.
	MediaImage MediaKind = "image"
	// MediaFile identifies a generic file.
	MediaFile MediaKind = "file"
	// MediaAudio identifies an audio file.
	MediaAudio MediaKind = "audio"
	// MediaVideo identifies a video file.
	MediaVideo MediaKind = "video"
)

func (k MediaKind) valid() bool {
	switch k {
	case MediaImage, MediaFile, MediaAudio, MediaVideo:
		return true
	}
	return false
}

// Media references a file stored on the Youdu server.
// [Client.Upload] returns a Media value that can be sent as [Content].
// [Client.Download] reads the file by its media ID.
type Media struct {
	// Kind identifies the media category.
	Kind MediaKind
	// ID is the Youdu media identifier.
	ID string
	// Name is the file name, if available.
	Name string
	// Size is the file size in bytes, or 0 if unknown.
	Size int64
	// Width and Height are the dimensions in pixels, or 0 if unknown.
	Width, Height int
	// Duration is the audio or video duration in server-reported units, or 0 if unknown.
	Duration int
	// ContentType is the MIME type, if available.
	ContentType string
}

func mediaFromWire(m wire.Media, kind MediaKind) Media {
	if !kind.valid() {
		kind = MediaFile
	}
	return Media{
		Kind:        kind,
		ID:          string(m.MediaID),
		Name:        m.Name,
		Size:        int64(m.Size),
		Width:       int(m.Width),
		Height:      int(m.Height),
		Duration:    int(m.Duration),
		ContentType: m.ContentType,
	}
}

func (m Media) wire() wire.Media {
	return wire.Media{
		MediaID:     wire.ID(m.ID),
		Name:        m.Name,
		Size:        wire.Int(m.Size),
		Width:       wire.Int(m.Width),
		Height:      wire.Int(m.Height),
		Duration:    wire.Int(m.Duration),
		ContentType: m.ContentType,
	}
}

// Upload uploads r as a file with the given kind and name. Pass the returned
// [Media] to [Client.Send] or [Incoming.Reply] to send the file.
//
// Upload returns [ErrNotStarted] before startup. Once started, it waits
// for an authenticated connection before reading r. It streams r
// if its length can be determined through Len or [io.Seeker]. If seeking
// cannot restore the original position, Upload fails before sending the file.
// For unknown lengths it buffers r in memory, checking ctx between reads.
// The default limit for unknown lengths is 8 MiB. [WithUploadBufferLimit]
// overrides it. With a positive limit, Upload reads at most
// one byte past it and rejects oversized inputs before making an upload request.
// A blocked read must return before buffering can observe cancellation.
func (c *Client) Upload(ctx context.Context, kind MediaKind, name string, r io.Reader) (Media, error) {
	if !kind.valid() {
		return Media{}, fmt.Errorf("youdubot: unknown media kind %q", kind)
	}
	if name == "" {
		return Media{}, errors.New("youdubot: media name is required")
	}
	if nilArgument(r) {
		return Media{}, errors.New("youdubot: media reader is nil")
	}
	if _, err := c.acquire(ctx); err != nil {
		return Media{}, err
	}
	contentType := cmp.Or(mime.TypeByExtension(filepath.Ext(name)), "application/octet-stream")
	body, err := newMultipartFile(ctx, name, contentType, r, c.cfg.uploadBufferLimit)
	if err != nil {
		return Media{}, err
	}
	// Buffering may outlast a connection. Use the current session token.
	cn, err := c.acquire(ctx)
	if err != nil {
		return Media{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.cfg.ep.http+uploadPath+"?"+url.Values{"kind": {string(kind)}}.Encode(), body)
	if err != nil {
		return Media{}, err
	}
	req.ContentLength = body.length
	req.Header.Set("Content-Type", body.contentType)
	req.Header.Set("X-Token", cn.token)

	resp, err := c.http.Do(req)
	if err != nil {
		return Media{}, &transport.RequestError{Operation: "upload", Cause: err}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Media{}, &MediaHTTPError{Operation: "upload", HTTPStatus: resp.StatusCode}
	}
	const responseLimit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, responseLimit+1))
	if err != nil {
		return Media{}, fmt.Errorf("youdubot: read upload response: %w", err)
	}
	var result wire.Upload
	if len(data) > responseLimit || json.Unmarshal(data, &result) != nil {
		return Media{}, errors.New("youdubot: decode upload response: invalid or oversized response")
	}
	if result.Code != nil && *result.Code != wire.CodeOK {
		return Media{}, &ProtocolError{Command: "upload", Code: *result.Code, Message: result.Msg}
	}
	node := result.Media
	if node.MediaID == "" && result.Data != nil {
		node = *result.Data
	}
	if node.MediaID == "" {
		return Media{}, errors.New("youdubot: upload response has no mediaId")
	}
	m := mediaFromWire(node, kind)
	m.Name = cmp.Or(m.Name, name)
	m.Size = cmp.Or(m.Size, body.fileSize)
	m.ContentType = cmp.Or(m.ContentType, contentType)
	return m, nil
}

// Download is an open media file. The caller must close it.
type Download struct {
	io.ReadCloser
	// ContentType is the response's Content-Type header, or empty if absent.
	ContentType string
	// Size is the length in bytes, or -1 if the server did not report it.
	Size int64
}

// Download opens a stream for the given media file. The caller must close the
// returned [Download]. Download returns [ErrNotStarted] before startup.
// Once started, it waits for authentication until ctx is done or the client stops.
func (c *Client) Download(ctx context.Context, m Media) (*Download, error) {
	if m.ID == "" {
		return nil, errors.New("youdubot: media ID is required")
	}
	kind := m.Kind
	if !kind.valid() {
		kind = MediaFile
	}
	cn, err := c.acquire(ctx)
	if err != nil {
		return nil, err
	}
	query := url.Values{"kind": {string(kind)}, "mediaId": {m.ID}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.ep.http+downloadPath+"?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Token", cn.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, &transport.RequestError{Operation: "download", Cause: err}
	}
	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		return nil, &MediaHTTPError{Operation: "download", HTTPStatus: resp.StatusCode}
	}
	return &Download{ReadCloser: resp.Body, ContentType: resp.Header.Get("Content-Type"), Size: resp.ContentLength}, nil
}

// multipartFile is a multipart request body with a single file field. The server requires Content-Length, so the
// head and tail parts are built up front and joined with the file content, without reading the whole file into memory.
type multipartFile struct {
	io.Reader
	length      int64
	fileSize    int64
	contentType string
}

func newMultipartFile(ctx context.Context, name, contentType string, r io.Reader, bufferLimit int64) (*multipartFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	size, ok, err := readerSize(r)
	if err != nil {
		return nil, err
	}
	if !ok {
		if bufferLimit > 0 && bufferLimit < math.MaxInt64 {
			r = io.LimitReader(r, bufferLimit+1)
		}
		data, err := io.ReadAll(contextReader{ctx: ctx, reader: r})
		if err != nil {
			return nil, fmt.Errorf("youdubot: read media: %w", err)
		}
		if bufferLimit > 0 && int64(len(data)) > bufferLimit {
			return nil, fmt.Errorf("youdubot: media exceeds upload buffer limit of %d bytes", bufferLimit)
		}
		r, size = bytes.NewReader(data), int64(len(data))
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", multipart.FileContentDisposition("file", name))
	header.Set("Content-Type", contentType)
	if _, err := w.CreatePart(header); err != nil {
		return nil, err
	}
	head := bytes.Clone(buf.Bytes())
	buf.Reset()
	if err := w.Close(); err != nil {
		return nil, err
	}
	tail := buf.Bytes()
	return &multipartFile{
		Reader:      io.MultiReader(bytes.NewReader(head), io.LimitReader(r, size), bytes.NewReader(tail)),
		length:      int64(len(head)) + size + int64(len(tail)),
		fileSize:    size,
		contentType: w.FormDataContentType(),
	}, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func readerSize(r io.Reader) (int64, bool, error) {
	switch v := r.(type) {
	case interface{ Len() int }:
		return int64(v.Len()), true, nil
	case io.Seeker:
		cur, err := v.Seek(0, io.SeekCurrent)
		if err != nil {
			return 0, false, nil
		}
		end, err := v.Seek(0, io.SeekEnd)
		// Buffering is safe only if we can still read from the original offset.
		if _, restoreErr := v.Seek(cur, io.SeekStart); restoreErr != nil {
			return 0, false, fmt.Errorf("youdubot: restore media reader position: %w", restoreErr)
		}
		if err == nil {
			return end - cur, true, nil
		}
	}
	return 0, false, nil
}
