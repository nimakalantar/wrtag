package checks_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.senan.xyz/wrtag/checks"
)

func TestParseImportSpec(t *testing.T) {
	t.Parallel()

	spec, err := checks.ParseImportSpec("badfiles")
	require.NoError(t, err)
	assert.Equal(t, checks.ImportSpec{Name: "badfiles", Policy: checks.ImportPolicyWarn}, spec)

	spec, err = checks.ParseImportSpec("transcode skip-release")
	require.NoError(t, err)
	assert.Equal(t, checks.ImportSpec{Name: "transcode", Policy: checks.ImportPolicySkipRelease}, spec)

	spec, err = checks.ParseImportSpec("badfiles abort")
	require.NoError(t, err)
	assert.Equal(t, checks.ImportSpec{Name: "badfiles", Policy: checks.ImportPolicyAbort}, spec)

	_, err = checks.ParseImportSpec("")
	require.ErrorContains(t, err, "name must not be empty")
	_, err = checks.ParseImportSpec("badfiles nope")
	require.ErrorContains(t, err, "unknown import check policy")
	_, err = checks.ParseImportSpec("badfiles skip-release extra")
	require.ErrorContains(t, err, "unexpected import check arguments")
}

func TestResolveImportChecks(t *testing.T) {
	t.Parallel()

	available := []checks.Check{
		checks.NewBadfilesCheck(checks.BadfilesCheckConfig{}),
		checks.NewTranscodeCheck(checks.TranscodeCheckConfig{}),
		checks.NewDuplicatesCheck(checks.DuplicatesCheckConfig{}),
	}
	resolved, err := checks.ResolveImportChecks([]checks.ImportSpec{
		{Name: "badfiles", Policy: checks.ImportPolicySkipRelease},
		{Name: "transcode"},
	}, available)
	require.NoError(t, err)
	require.Len(t, resolved, 2)
	assert.Equal(t, "badfiles", resolved[0].Check.Name())
	assert.Equal(t, checks.ImportPolicySkipRelease, resolved[0].Policy)
	assert.Equal(t, "transcode", resolved[1].Check.Name())
	assert.Equal(t, checks.ImportPolicyWarn, resolved[1].Policy)

	_, err = checks.ResolveImportChecks([]checks.ImportSpec{{Name: "nope"}}, available)
	require.ErrorContains(t, err, `unknown import check "nope"`)

	_, err = checks.ResolveImportChecks([]checks.ImportSpec{{Name: "duplicates"}}, available)
	require.ErrorContains(t, err, `check "duplicates" cannot run on a single release import`)

	_, err = checks.ResolveImportChecks([]checks.ImportSpec{{Name: "badfiles", Policy: "nope"}}, available)
	require.ErrorContains(t, err, "unknown import check policy")
}

func TestRunImportChecksPolicies(t *testing.T) {
	t.Parallel()

	subject := checks.Subject{Dir: "/incoming/release", Tracks: []checks.Track{{Path: "/incoming/release/01.flac"}}}
	newCheck := func(findings []checks.Finding, err error) *fakeCheck {
		return &fakeCheck{name: "fake", fn: func(checks.Subject) ([]checks.Finding, error) {
			return findings, err
		}}
	}
	warning := []checks.Finding{{Severity: checks.SeverityWarning, Path: "/incoming/release/01.flac", Message: "bad"}}
	info := []checks.Finding{{Severity: checks.SeverityInfo, Path: "/incoming/release/01.flac", Message: "info"}}

	t.Run("warn continues", func(t *testing.T) {
		t.Parallel()
		err := checks.RunImportChecks(context.Background(), []checks.ImportCheck{
			{Check: newCheck(warning, nil), Policy: checks.ImportPolicyWarn},
		}, subject)
		require.NoError(t, err)
	})

	t.Run("skip-release on warning", func(t *testing.T) {
		t.Parallel()
		err := checks.RunImportChecks(context.Background(), []checks.ImportCheck{
			{Check: newCheck(warning, nil), Policy: checks.ImportPolicySkipRelease},
		}, subject)
		require.ErrorIs(t, err, checks.ErrImportCheckSkipped)
		assert.Contains(t, err.Error(), "fake")
		assert.Contains(t, err.Error(), "bad")
	})

	t.Run("abort on warning", func(t *testing.T) {
		t.Parallel()
		err := checks.RunImportChecks(context.Background(), []checks.ImportCheck{
			{Check: newCheck(warning, nil), Policy: checks.ImportPolicyAbort},
		}, subject)
		require.ErrorIs(t, err, checks.ErrImportCheckAborted)
	})

	t.Run("info does not trigger policy", func(t *testing.T) {
		t.Parallel()
		err := checks.RunImportChecks(context.Background(), []checks.ImportCheck{
			{Check: newCheck(info, nil), Policy: checks.ImportPolicySkipRelease},
		}, subject)
		require.NoError(t, err)
	})

	t.Run("check error wraps", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("boom")
		err := checks.RunImportChecks(context.Background(), []checks.ImportCheck{
			{Check: newCheck(nil, boom), Policy: checks.ImportPolicySkipRelease},
		}, subject)
		require.ErrorIs(t, err, boom)
		assert.ErrorContains(t, err, `import check "fake"`)
	})

	t.Run("default policy warns", func(t *testing.T) {
		t.Parallel()
		err := checks.RunImportChecks(context.Background(), []checks.ImportCheck{
			{Check: newCheck(warning, nil)},
		}, subject)
		require.NoError(t, err)
	})
}
