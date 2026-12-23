package subsonicupdate

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag/addon"
	"go.senan.xyz/wrtag/subsonic"
)

func TestFlushOncePerBatch(t *testing.T) {
	t.Parallel()

	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{"status": "ok"},
		})
	}))
	defer srv.Close()

	addn, err := NewSubsonicUpdateAddon("")
	require.NoError(t, err)
	addn.Configure(addon.Services{Subsonic: &subsonic.Client{
		BaseURL:    srv.URL,
		User:       "alice",
		Password:   "secret",
		HTTPClient: srv.Client(),
	}})

	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			require.NoError(t, addn.ProcessRelease(t.Context(), "", []string{"/tmp/track.flac"}))
		})
	}
	wg.Wait()

	require.NoError(t, addn.Flush(t.Context()))
	assert.Equal(t, int32(1), requests.Load())

	// a clean flush does nothing
	require.NoError(t, addn.Flush(t.Context()))
	assert.Equal(t, int32(1), requests.Load())

	require.NoError(t, addn.ProcessRelease(t.Context(), "", []string{"/tmp/track.flac"}))
	require.NoError(t, addn.Flush(t.Context()))
	assert.Equal(t, int32(2), requests.Load())
}

func TestConcurrentFlushSingleRequest(t *testing.T) {
	t.Parallel()

	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{"status": "ok"},
		})
	}))
	defer srv.Close()

	addn, err := NewSubsonicUpdateAddon("")
	require.NoError(t, err)
	addn.Configure(addon.Services{Subsonic: &subsonic.Client{
		BaseURL:    srv.URL,
		User:       "u",
		Password:   "p",
		HTTPClient: srv.Client(),
	}})
	require.NoError(t, addn.ProcessRelease(t.Context(), "", []string{"/tmp/track.flac"}))

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			require.NoError(t, addn.Flush(t.Context()))
		})
	}
	wg.Wait()

	assert.Equal(t, int32(1), requests.Load())
}

func TestFlushNotConfigured(t *testing.T) {
	t.Parallel()

	addn, err := NewSubsonicUpdateAddon("")
	require.NoError(t, err)
	require.NoError(t, addn.ProcessRelease(t.Context(), "", nil))
	require.Error(t, addn.Flush(t.Context()))
}
