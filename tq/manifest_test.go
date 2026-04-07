package tq

import (
	"testing"

	"github.com/git-lfs/git-lfs/v3/lfsapi"
	"github.com/git-lfs/git-lfs/v3/lfshttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManifestIsConfigurable(t *testing.T) {
	cli, err := lfsapi.NewClient(lfshttp.NewContext(nil, nil, map[string]string{
		"lfs.transfer.maxretries": "3",
	}))
	require.Nil(t, err)

	m := NewManifest(nil, cli, "", "")
	assert.Equal(t, 3, m.MaxRetries())
}

func TestManifestClampsValidValues(t *testing.T) {
	cli, err := lfsapi.NewClient(lfshttp.NewContext(nil, nil, map[string]string{
		"lfs.transfer.maxretries": "-1",
	}))
	require.Nil(t, err)

	m := NewManifest(nil, cli, "", "")
	assert.Equal(t, 8, m.MaxRetries())
}

func TestManifestIgnoresNonInts(t *testing.T) {
	cli, err := lfsapi.NewClient(lfshttp.NewContext(nil, nil, map[string]string{
		"lfs.transfer.maxretries": "not_an_int",
	}))
	require.Nil(t, err)

	m := NewManifest(nil, cli, "", "")
	assert.Equal(t, 8, m.MaxRetries())
}

func TestMatchAdvertisedTransfersCustomMatch(t *testing.T) {
	dl := map[string]NewAdapterFunc{"desync": nil, "other": nil}
	ul := map[string]NewAdapterFunc{"desync": nil}

	name, idx := matchAdvertisedTransfers([]string{"desync", "basic"}, "download", dl, ul)
	assert.Equal(t, "desync", name)
	assert.Equal(t, 0, idx)
}

func TestMatchAdvertisedTransfersPreferenceOrder(t *testing.T) {
	// Both "alpha" and "beta" are registered, but "beta" is preferred by server.
	dl := map[string]NewAdapterFunc{"alpha": nil, "beta": nil}
	ul := map[string]NewAdapterFunc{"alpha": nil, "beta": nil}

	name, idx := matchAdvertisedTransfers([]string{"basic", "beta", "alpha", "ssh"}, "download", dl, ul)
	assert.Equal(t, "beta", name)
	assert.Equal(t, 1, idx)
}

func TestMatchAdvertisedTransfersBuiltinsExcluded(t *testing.T) {
	// Even if adapters exist for built-in names, they are excluded.
	dl := map[string]NewAdapterFunc{"basic": nil, "ssh": nil, "tus": nil}
	ul := map[string]NewAdapterFunc{"basic": nil}

	name, _ := matchAdvertisedTransfers([]string{"basic", "ssh", "tus"}, "download", dl, ul)
	assert.Equal(t, "", name)
}

func TestMatchAdvertisedTransfersNoMatch(t *testing.T) {
	dl := map[string]NewAdapterFunc{"desync": nil}
	ul := map[string]NewAdapterFunc{}

	name, _ := matchAdvertisedTransfers([]string{"basic", "ssh"}, "download", dl, ul)
	assert.Equal(t, "", name)
}

func TestMatchAdvertisedTransfersEmptyList(t *testing.T) {
	dl := map[string]NewAdapterFunc{"desync": nil}
	ul := map[string]NewAdapterFunc{"desync": nil}

	name, _ := matchAdvertisedTransfers(nil, "download", dl, ul)
	assert.Equal(t, "", name)

	name, _ = matchAdvertisedTransfers([]string{}, "download", dl, ul)
	assert.Equal(t, "", name)
}

func TestMatchAdvertisedTransfersDownloadOnly(t *testing.T) {
	// Adapter registered for download only — matches for download operation.
	dl := map[string]NewAdapterFunc{"desync": nil}
	ul := map[string]NewAdapterFunc{}

	name, _ := matchAdvertisedTransfers([]string{"desync"}, "download", dl, ul)
	assert.Equal(t, "desync", name)

	// Same adapter should NOT match for upload operation.
	name, _ = matchAdvertisedTransfers([]string{"desync"}, "upload", dl, ul)
	assert.Equal(t, "", name)
}
