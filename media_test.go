package youdubot_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

func TestMediaValidatesArgumentsBeforeWaitingForConnection(t *testing.T) {
	t.Parallel()

	client, err := youdubot.New("localhost", "test-bot", "secret")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = client.Upload(ctx, "unknown", "file.txt", strings.NewReader("content"))
	require.ErrorContains(t, err, "unknown media kind")
	_, err = client.Upload(ctx, youdubot.MediaFile, "", strings.NewReader("content"))
	require.ErrorContains(t, err, "media name is required")
	_, err = client.Download(ctx, youdubot.Media{})
	require.ErrorContains(t, err, "media ID is required")
}

func TestUploadResponseErrors(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		status   int
		response string
		want     string
		protocol *youdubot.ProtocolError
	}{
		{name: "HTTP error", status: http.StatusServiceUnavailable, response: "try again later\n", want: "503 Service Unavailable: try again later"},
		{name: "malformed response", status: http.StatusOK, response: `{"data":`, want: "decode upload response"},
		{name: "missing media ID", status: http.StatusOK, response: `{"errCode":0}`, want: "upload response has no mediaId"},
		{
			name: "protocol error", status: http.StatusOK,
			response: `{"errCode":403,"errMsg":"upload denied","mediaId":"ignored"}`,
			protocol: &youdubot.ProtocolError{Command: "upload", Code: 403, Message: "upload denied"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := newFakeServer(t, func(s fakeSocket) {
				if _, ok := s.accept(map[string]any{"token": "session"}); ok {
					s.drain()
				}
			}, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, err := io.WriteString(w, tt.response)
				assert.NoError(t, err)
			})
			h := start(t, server, newRecorder())

			media, err := h.client.Upload(h.ctx, youdubot.MediaFile, "file.txt", strings.NewReader("content"))
			assert.Zero(t, media)
			if tt.protocol != nil {
				var protocol *youdubot.ProtocolError
				require.ErrorAs(t, err, &protocol)
				assert.Equal(t, tt.protocol, protocol)
				return
			}
			require.ErrorContains(t, err, tt.want)
		})
	}
}

func TestUploadDeterminesMultipartLength(t *testing.T) {
	t.Parallel()

	const content = "file body"
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok {
			s.drain()
		}
	}, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		assert.EqualValues(t, len(body), r.ContentLength)
		assert.Empty(t, r.TransferEncoding)
		r.Body = io.NopCloser(bytes.NewReader(body))
		file, header, err := r.FormFile("file")
		if !assert.NoError(t, err) {
			return
		}
		defer func() { assert.NoError(t, file.Close()) }()
		assert.Equal(t, "file.txt", header.Filename)
		got, err := io.ReadAll(file)
		assert.NoError(t, err)
		assert.Equal(t, content, string(got))
		_, err = io.WriteString(w, `{"mediaId":"file-1"}`)
		assert.NoError(t, err)
	})
	h := start(t, server, newRecorder())

	t.Run("seekable reader at a nonzero offset", func(t *testing.T) {
		const prefix = "skip this prefix: "
		reader := strings.NewReader(prefix + content)
		_, err := reader.Seek(int64(len(prefix)), io.SeekStart)
		require.NoError(t, err)
		// Expose Seek without Len, so Upload has to determine the remaining length.
		media, err := h.client.Upload(h.ctx, youdubot.MediaFile, "file.txt", struct{ io.ReadSeeker }{reader})
		require.NoError(t, err)
		assert.Equal(t, "file-1", media.ID)
		assert.EqualValues(t, len(content), media.Size)
	})
	t.Run("reader without a length", func(t *testing.T) {
		reader := uploadReaderFunc(strings.NewReader(content).Read)
		media, err := h.client.Upload(h.ctx, youdubot.MediaFile, "file.txt", reader)
		require.NoError(t, err)
		assert.Equal(t, "file-1", media.ID)
		assert.EqualValues(t, len(content), media.Size)
	})
}
