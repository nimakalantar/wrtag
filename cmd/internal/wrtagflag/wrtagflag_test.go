package wrtagflag

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag"
	"go.senan.xyz/wrtag/addon"
	"go.senan.xyz/wrtag/checks"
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

	require.NoError(t, Configure(cfg))

	assert.Equal(t, cfg.MusicBrainzClient.BaseURL, cfg.MusicBrainzUserClient.BaseURL)
	assert.Same(t, httpClient, cfg.MusicBrainzUserClient.HTTPClient)
	assert.Same(t, limiter, cfg.MusicBrainzUserClient.Limiter)
	assert.Equal(t, "alice", cfg.MusicBrainzUserClient.Username)
	assert.Equal(t, "secret", cfg.MusicBrainzUserClient.Password)

	require.Equal(t, 1, testAddon.calls)
	assert.Same(t, &cfg.MusicBrainzUserClient, testAddon.services.MusicBrainz)
	assert.Equal(t, cfg.MusicBrainzCollection, testAddon.services.MusicBrainzCollection)
}

func TestBadfilesCommandParser(t *testing.T) {
	t.Parallel()

	commands := map[string][]string{}
	parser := badfilesCommandParser{commands: commands}

	require.NoError(t, parser.Set(".ogg ogginfo -q"))
	require.NoError(t, parser.Set("MP3 mp3val -f"))
	require.NoError(t, parser.Set(".flac 'flac' --test --warnings-as-errors --silent"))
	assert.Equal(t, []string{"ogginfo", "-q"}, commands[".ogg"])
	assert.Equal(t, []string{"mp3val", "-f"}, commands[".mp3"])
	assert.Equal(t, []string{"flac", "--test", "--warnings-as-errors", "--silent"}, commands[".flac"])
	assert.Equal(t, ".flac flac --test --warnings-as-errors --silent, .mp3 mp3val -f, .ogg ogginfo -q", parser.String())

	err := parser.Set(".mp3")
	require.Error(t, err)
	assert.ErrorContains(t, err, "invalid badfiles command format")

	err = parser.Set(`".ogg" "unterminated`)
	require.Error(t, err)
	assert.ErrorContains(t, err, "parse badfiles command")
}

func TestImportCheckParser(t *testing.T) {
	t.Parallel()

	var specs []checks.ImportSpec
	parser := importCheckParser{specs: &specs}
	require.NoError(t, parser.Set("badfiles skip-release"))
	require.NoError(t, parser.Set("transcode"))
	assert.Equal(t, []checks.ImportSpec{
		{Name: "badfiles", Policy: checks.ImportPolicySkipRelease},
		{Name: "transcode", Policy: checks.ImportPolicyWarn},
	}, specs)
	assert.Equal(t, "badfiles skip-release, transcode warn", parser.String())

	require.Error(t, parser.Set(""))
	require.Error(t, parser.Set("badfiles nope"))
	require.Error(t, parser.Set("badfiles warn extra"))
}

func TestConfigureImportChecks(t *testing.T) {
	t.Parallel()

	cfg := &wrtag.Config{
		ImportCheckSpecs: []checks.ImportSpec{
			{Name: "badfiles", Policy: checks.ImportPolicySkipRelease},
			{Name: "transcode"},
		},
	}
	require.NoError(t, Configure(cfg))
	require.Len(t, cfg.ImportChecks, 2)
	assert.Equal(t, "badfiles", cfg.ImportChecks[0].Check.Name())
	assert.Equal(t, checks.ImportPolicySkipRelease, cfg.ImportChecks[0].Policy)
	assert.Equal(t, "transcode", cfg.ImportChecks[1].Check.Name())
	assert.Equal(t, checks.ImportPolicyWarn, cfg.ImportChecks[1].Policy)

	cfg = &wrtag.Config{ImportCheckSpecs: []checks.ImportSpec{{Name: "nope"}}}
	require.ErrorContains(t, Configure(cfg), `unknown import check "nope"`)
}
