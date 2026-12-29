package checks

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFormatTranscodeReason(t *testing.T) {
	t.Parallel()

	t.Run("empty", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, formatTranscodeReason(""))
		assert.Empty(t, formatTranscodeReason("   "))
	})

	t.Run("plain reason", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "Probable transcoding", formatTranscodeReason("Probable transcoding"))
	})

	t.Run("flac-detective rules are grouped and readable", func(t *testing.T) {
		t.Parallel()

		reason := "R11A: no tape hiss — the band above 17500 Hz is digital silence (-72 dB), which a cassette cannot leave" +
			" | R11B: Sharp digital cut (-10.9 dB/kHz) (likely digital)" +
			" | Constant MP3 bitrate detected (Spectral): 224 kbps" +
			" | R1: the band above 17500 Hz sits at -72 dB — digital silence, the mark of a codec low-pass" +
			" | R2: Cutoff 17500 Hz < 20000 Hz (+12pts)" +
			" | R15: the stereo side channel dies in runs of 5 bins above 10 kHz — independent witness, no points" +
			" | R18: the stereo side channel steps down 23 dB at 14000 Hz (joint-stereo coding) — independent witness, no points"

		want := "MP3 bitrate: constant spectral bitrate 224 kbps / the band above 17500 Hz sits at -72 dB — digital silence, the mark of a codec low-pass; " +
			"cutoff: Cutoff 17500 Hz < 20000 Hz (+12pts); " +
			"stereo witness: the stereo side channel dies in runs of 5 bins above 10 kHz / the stereo side channel steps down 23 dB at 14000 Hz (joint-stereo coding); " +
			"cassette check: no tape hiss — the band above 17500 Hz is digital silence (-72 dB), which a cassette cannot leave / Sharp digital cut (-10.9 dB/kHz) (likely digital)"

		assert.Equal(t, want, formatTranscodeReason(reason))
	})

	t.Run("unknown rules are kept", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "R99: something new; note", formatTranscodeReason("R99: something new | note"))
	})
}
