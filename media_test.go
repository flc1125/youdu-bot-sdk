package youdubot_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	youdubot "github.com/flc1125/youdu-bot-sdk"
)

func TestMediaBeforeStart(t *testing.T) {
	t.Parallel()
	server := newFakeServer(t, func(fakeSocket) { t.Error("unexpected connection") },
		func(http.ResponseWriter, *http.Request) { t.Error("unexpected media request") })
	client := newClient(t, server)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var reads int
	reader := uploadReaderFunc(func([]byte) (int, error) {
		reads++
		return 0, io.EOF
	})
	media, err := client.Upload(ctx, youdubot.MediaFile, "file.txt", reader)
	require.ErrorIs(t, err, youdubot.ErrNotStarted)
	assert.Zero(t, media)
	assert.Zero(t, reads)
	body, err := client.Download(ctx, youdubot.Media{ID: "file"})
	if body != nil {
		_ = body.Close()
	}
	require.ErrorIs(t, err, youdubot.ErrNotStarted)
	assert.Nil(t, body)
	assert.NoError(t, ctx.Err(), "idle media operations must not wait for the caller's deadline")
}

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
	for _, r := range []io.Reader{nil, (*bytes.Buffer)(nil), uploadReaderFunc(nil)} {
		media, err := client.Upload(ctx, youdubot.MediaFile, "file.txt", r)
		assert.ErrorContains(t, err, "reader", "%T", r)
		assert.Zero(t, media)
	}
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
		{name: "HTTP error", status: http.StatusServiceUnavailable, response: "private server diagnostics\n", want: "503"},
		{name: "malformed response", status: http.StatusOK, response: `{"data":`, want: "decode upload response"},
		{name: "second object", status: 200, response: `{"mediaId":"ok"} {"errCode":403}`, want: "decode upload response"},
		{name: "trailing garbage", status: 200, response: `{"mediaId":"ok"} x`, want: "decode upload response"},
		{name: "oversized", status: 200, response: `{"mediaId":"ok"}` + strings.Repeat(" ", 1<<20), want: "decode upload response"},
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
			h := start(t, server, youdubot.Handlers{})

			media, err := h.client.Upload(h.ctx, youdubot.MediaFile, "file.txt", strings.NewReader("content"))
			assert.Zero(t, media)
			if tt.protocol != nil {
				var protocol *youdubot.ProtocolError
				require.ErrorAs(t, err, &protocol)
				assert.Equal(t, tt.protocol, protocol)
				assert.NotContains(t, err.Error(), protocol.Message)
				return
			}
			require.ErrorContains(t, err, tt.want)
			if tt.status != http.StatusOK {
				assert.NotContains(t, err.Error(), "private")
				var failed *youdubot.MediaHTTPError
				require.ErrorAs(t, err, &failed)
				assert.Equal(t, "upload", failed.Operation)
				assert.Equal(t, tt.status, failed.HTTPStatus)
			}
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
	h := start(t, server, youdubot.Handlers{})

	const prefix = "skip this prefix: "
	reader := strings.NewReader(prefix + content)
	// Expose Read and Seek without Len to exercise length detection by seeking.
	for _, tt := range []struct {
		name   string
		reader io.Reader
	}{
		{"seekable at a nonzero offset", struct{ io.ReadSeeker }{reader}},
		{"without a length", uploadReaderFunc(reader.Read)},
		{"cannot report current offset", failingSeekReader{reader, io.SeekCurrent}},
		{"cannot seek to the end", failingSeekReader{reader, io.SeekEnd}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := reader.Seek(int64(len(prefix)), io.SeekStart)
			require.NoError(t, err)
			media, err := h.client.Upload(h.ctx, youdubot.MediaFile, "file.txt", tt.reader)
			require.NoError(t, err)
			assert.Equal(t, "file-1", media.ID)
			assert.EqualValues(t, len(content), media.Size)
		})
	}
}

func TestUploadBufferLimit(t *testing.T) {
	t.Parallel()

	uploads := make(chan string, 3)
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok {
			s.drain()
		}
	}, func(w http.ResponseWriter, r *http.Request) {
		file, _, err := r.FormFile("file")
		if !assert.NoError(t, err) {
			return
		}
		defer func() { assert.NoError(t, file.Close()) }()
		data, err := io.ReadAll(file)
		assert.NoError(t, err)
		uploads <- string(data)
		_, _ = io.WriteString(w, `{"mediaId":"file-1"}`)
	})
	h := start(t, server, youdubot.Handlers{}, youdubot.WithUploadBufferLimit(3))

	r := strings.NewReader("abcdef")
	media, err := h.client.Upload(h.ctx, youdubot.MediaFile, "file.txt", uploadReaderFunc(r.Read))
	require.ErrorContains(t, err, "buffer limit")
	assert.Zero(t, media)
	assert.Empty(t, uploads)
	assert.Equal(t, 2, r.Len(), "read at most one byte beyond the limit")

	// An unknown length at the limit fits. Larger known lengths can stream.
	_, err = h.client.Upload(h.ctx, youdubot.MediaFile, "file.txt", uploadReaderFunc(strings.NewReader("abc").Read))
	require.NoError(t, err)
	assert.Equal(t, "abc", receive(t, h.ctx, uploads))
	_, err = h.client.Upload(h.ctx, youdubot.MediaFile, "file.txt", strings.NewReader("abcdef"))
	require.NoError(t, err)
	assert.Equal(t, "abcdef", receive(t, h.ctx, uploads))
}

func TestUploadFailsWhenReaderPositionCannotBeRestored(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok {
			s.drain()
		}
	}, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("upload sent after losing the original reader position")
		_, _ = io.WriteString(w, `{"mediaId":"unexpected"}`)
	})
	h := start(t, server, youdubot.Handlers{})

	r := failingSeekReader{strings.NewReader("hello"), io.SeekStart}
	media, err := h.client.Upload(h.ctx, youdubot.MediaFile, "file.txt", r)
	require.ErrorIs(t, err, errTestSeek)
	assert.Zero(t, media)
}

var errTestSeek = errors.New("test reader cannot seek from that origin")

type failingSeekReader struct {
	io.ReadSeeker
	whence int
}

func (r failingSeekReader) Seek(offset int64, whence int) (int64, error) {
	if whence == r.whence {
		return 0, errTestSeek
	}
	return r.ReadSeeker.Seek(offset, whence)
}

func TestDownloadDoesNotFollowRedirect(t *testing.T) {
	t.Parallel()

	var redirected atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)
	server := newFakeServer(t, func(s fakeSocket) {
		if _, ok := s.accept(map[string]any{"token": "session"}); ok {
			s.drain()
		}
	}, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "session", r.Header.Get("X-Token"))
		assert.Equal(t, "file", r.URL.Query().Get("kind"))
		http.Redirect(w, r, target.URL, http.StatusFound)
	})
	h := start(t, server, youdubot.Handlers{})

	body, err := h.client.Download(h.ctx, youdubot.Media{ID: "file-1"})
	if body != nil {
		assert.NoError(t, body.Close())
	}
	require.ErrorContains(t, err, "302")
	assert.NotContains(t, err.Error(), target.URL)
	var failed *youdubot.MediaHTTPError
	require.ErrorAs(t, err, &failed)
	assert.Equal(t, "download", failed.Operation)
	assert.Equal(t, http.StatusFound, failed.HTTPStatus)
	assert.False(t, redirected.Load(), "the redirect target must not receive the authenticated request")
}

func TestMediaCancellationDuringRequest(t *testing.T) {
	t.Parallel()

	for _, operation := range []string{"upload", "download"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			started := make(chan struct{}, 1)
			release := make(chan struct{})
			defer close(release)
			server := newFakeServer(t, func(s fakeSocket) {
				if _, ok := s.accept(map[string]any{"token": "session"}); ok {
					s.drain()
				}
			}, func(_ http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/cgi/bot/file/"+operation, r.URL.Path)
				_, err := io.Copy(io.Discard, r.Body)
				if assert.NoError(t, err) {
					started <- struct{}{}
				}
				<-release
			})
			h := start(t, server, youdubot.Handlers{})
			ctx, cancel := context.WithCancel(h.ctx)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				if operation == "upload" {
					_, err := h.client.Upload(ctx, youdubot.MediaFile, "file.txt", strings.NewReader("content"))
					result <- err
					return
				}
				body, err := h.client.Download(ctx, youdubot.Media{Kind: youdubot.MediaFile, ID: "file-1"})
				if body != nil {
					_ = body.Close()
				}
				result <- err
			}()
			receive(t, h.ctx, started)
			cancel()
			err := receive(t, h.ctx, result)
			require.ErrorIs(t, err, context.Canceled)
			assert.ErrorContains(t, err, "youdubot: "+operation)
			assert.NotContains(t, err.Error(), "file-1")
		})
	}
}

func TestMediaWaitEndsWhenClientStops(t *testing.T) {
	t.Parallel()

	var connections atomic.Int32
	endSession := make(chan struct{})
	server := newFakeServer(t, func(s fakeSocket) {
		if connections.Add(1) == 1 {
			if _, ok := s.accept(map[string]any{"token": "session"}); ok {
				select {
				case <-endSession:
				case <-s.ctx.Done():
				}
			}
			return
		}
		if auth, ok := s.read(); ok {
			s.ack(auth, youdubot.CodeAuthFailed, nil)
		}
	}, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("media request sent after the client stopped")
		w.WriteHeader(http.StatusInternalServerError)
	})
	h := start(t, server, youdubot.Handlers{})

	reader := uploadReaderFunc(func(p []byte) (int, error) {
		close(endSession)
		var protocol *youdubot.ProtocolError
		require.ErrorAs(t, receive(t, h.ctx, h.result), &protocol)
		require.Equal(t, youdubot.CodeAuthFailed, protocol.Code)
		return copy(p, "buffered content"), io.EOF
	})
	_, err := h.client.Upload(h.ctx, youdubot.MediaFile, "file.txt", reader)
	require.ErrorIs(t, err, youdubot.ErrClosed)
	body, err := h.client.Download(h.ctx, youdubot.Media{Kind: youdubot.MediaFile, ID: "file-1"})
	if body != nil {
		assert.NoError(t, body.Close())
	}
	require.ErrorIs(t, err, youdubot.ErrClosed)
}
