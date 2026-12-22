package subsonic

import (
	"crypto/md5" //nolint:gosec // Subsonic token authentication requires MD5
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStartScanTokenAuth(t *testing.T) {
	t.Parallel()

	var gotQuery map[string][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/rest/startScan.view", r.URL.Path)
		assert.Equal(t, http.MethodGet, r.Method)
		gotQuery = r.URL.Query()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{"status": "ok", "version": "1.16.1"},
		})
	}))
	defer srv.Close()

	client := &Client{
		BaseURL:    srv.URL,
		User:       "alice",
		Password:   "secret",
		Auth:       AuthToken,
		HTTPClient: srv.Client(),
	}
	require.NoError(t, client.StartScan(t.Context()))

	assert.Equal(t, []string{"alice"}, gotQuery["u"])
	assert.Equal(t, []string{"1.16.1"}, gotQuery["v"])
	assert.Equal(t, []string{"wrtag"}, gotQuery["c"])
	assert.Equal(t, []string{"json"}, gotQuery["f"])
	assert.Empty(t, gotQuery["p"])
	salt := gotQuery["s"][0]
	assert.NotEmpty(t, salt)
	sum := md5.Sum([]byte("secret" + salt)) //nolint:gosec // Subsonic token authentication requires MD5
	assert.Equal(t, []string{hex.EncodeToString(sum[:])}, gotQuery["t"])
}

func TestStartScanPasswordAuth(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		password string
		wantP    string
	}{
		{name: "plain", password: "secret", wantP: "secret"},
		{name: "enc", password: "enc:" + hex.EncodeToString([]byte("secret")), wantP: "enc:" + hex.EncodeToString([]byte("secret"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var gotQuery map[string][]string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotQuery = r.URL.Query()
				_ = json.NewEncoder(w).Encode(map[string]any{
					"subsonic-response": map[string]any{"status": "ok"},
				})
			}))
			defer srv.Close()

			client := &Client{
				BaseURL:    srv.URL,
				User:       "alice",
				Password:   tc.password,
				Auth:       AuthPassword,
				HTTPClient: srv.Client(),
			}
			require.NoError(t, client.StartScan(t.Context()))

			assert.Equal(t, []string{"alice"}, gotQuery["u"])
			assert.Equal(t, []string{tc.wantP}, gotQuery["p"])
			assert.Empty(t, gotQuery["t"])
			assert.Empty(t, gotQuery["s"])
		})
	}
}

func TestStartScanTokenAuthEncPassword(t *testing.T) {
	t.Parallel()

	var gotQuery map[string][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{"status": "ok"},
		})
	}))
	defer srv.Close()

	enc := "enc:" + hex.EncodeToString([]byte("secret"))
	client := &Client{
		BaseURL:    srv.URL,
		User:       "alice",
		Password:   enc,
		Auth:       AuthToken,
		HTTPClient: srv.Client(),
	}
	require.NoError(t, client.StartScan(t.Context()))

	salt := gotQuery["s"][0]
	sum := md5.Sum([]byte("secret" + salt)) //nolint:gosec // Subsonic token authentication requires MD5
	assert.Equal(t, []string{hex.EncodeToString(sum[:])}, gotQuery["t"])
}

func TestStartScanErrorResponse(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"subsonic-response": map[string]any{
				"status": "failed",
				"error":  map[string]any{"code": 40, "message": "wrong username or password"},
			},
		})
	}))
	defer srv.Close()

	client := &Client{BaseURL: srv.URL, User: "alice", Password: "secret", HTTPClient: srv.Client()}
	err := client.StartScan(t.Context())
	require.Error(t, err)
	assert.ErrorContains(t, err, "wrong username or password")
}

func TestStartScanHTTPErrorAndValidation(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	client := &Client{BaseURL: srv.URL, User: "alice", Password: "secret", HTTPClient: srv.Client()}
	require.Error(t, client.StartScan(t.Context()))

	require.Error(t, (&Client{BaseURL: srv.URL, Password: "x"}).StartScan(t.Context()))
	require.Error(t, (&Client{User: "u", Password: "x"}).StartScan(t.Context()))
	require.Error(t, (&Client{BaseURL: srv.URL, User: "u"}).StartScan(t.Context()))
	require.Error(t, (&Client{BaseURL: srv.URL, User: "u", Password: "enc:zz", Auth: AuthPassword}).StartScan(t.Context()))
	require.Error(t, (&Client{BaseURL: srv.URL, User: "u", Password: "x", Auth: "other"}).StartScan(t.Context()))
}
