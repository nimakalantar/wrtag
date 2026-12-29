package wrtagflag

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
