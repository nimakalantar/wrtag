package wrtagflag

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag"
	"go.senan.xyz/wrtag/addon"
	"go.senan.xyz/wrtag/musicbrainz"
	"golang.org/x/time/rate"
)

type configurableTestAddon struct {
	services addon.Services
	calls    int
}

func (a *configurableTestAddon) Check() error   { return nil }
func (a *configurableTestAddon) String() string { return "test" }
func (a *configurableTestAddon) ProcessRelease(context.Context, string, []string) error {
	return nil
}
func (a *configurableTestAddon) Configure(services addon.Services) {
	a.services = services
	a.calls++
}

func TestConfigure(t *testing.T) {
	t.Parallel()

	httpClient := &http.Client{}
	limiter := rate.NewLimiter(rate.Inf, 0)
	testAddon := &configurableTestAddon{}
	cfg := &wrtag.Config{
		MusicBrainzClient: musicbrainz.MBClient{
			BaseURL:    "https://musicbrainz.example/ws/2/",
			HTTPClient: httpClient,
			Limiter:    limiter,
		},
		MusicBrainzUserClient: musicbrainz.UserClient{Username: "alice", Password: "secret"},
		MusicBrainzCollection: "11111111-1111-1111-1111-111111111111",
		Addons:                []addon.Addon{testAddon},
	}

	Configure(cfg)

	assert.Equal(t, cfg.MusicBrainzClient.BaseURL, cfg.MusicBrainzUserClient.BaseURL)
	assert.Same(t, httpClient, cfg.MusicBrainzUserClient.HTTPClient)
	assert.Same(t, limiter, cfg.MusicBrainzUserClient.Limiter)
	assert.Equal(t, "alice", cfg.MusicBrainzUserClient.Username)
	assert.Equal(t, "secret", cfg.MusicBrainzUserClient.Password)

	require.Equal(t, 1, testAddon.calls)
	assert.Same(t, &cfg.MusicBrainzUserClient, testAddon.services.MusicBrainz)
	assert.Equal(t, cfg.MusicBrainzCollection, testAddon.services.MusicBrainzCollection)
}
