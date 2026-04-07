package lfshttp

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/git-lfs/git-lfs/v3/errors"
	sshp "github.com/git-lfs/git-lfs/v3/ssh"
	"github.com/stretchr/testify/assert"
)

func TestSSHCacheResolveFromCache(t *testing.T) {
	ssh := newFakeResolver()
	cache := withSSHCache(ssh).(*sshCache)
	cache.endpoints["userandhost//1//path//post"] = &sshAuthResponse{
		Href:      "cache",
		createdAt: time.Now(),
	}
	ssh.responses["userandhost"] = sshAuthResponse{Href: "real"}

	e := Endpoint{
		SSHMetadata: sshp.SSHMetadata{
			UserAndHost: "userandhost",
			Port:        "1",
			Path:        "path",
		},
	}

	res, err := cache.Resolve(e, "post")
	assert.Nil(t, err)
	assert.Equal(t, "cache", res.Href)
}

func TestSSHCacheResolveFromCacheWithFutureExpiresAt(t *testing.T) {
	ssh := newFakeResolver()
	cache := withSSHCache(ssh).(*sshCache)
	cache.endpoints["userandhost//1//path//post"] = &sshAuthResponse{
		Href:      "cache",
		ExpiresAt: time.Now().Add(time.Duration(1) * time.Hour),
		createdAt: time.Now(),
	}
	ssh.responses["userandhost"] = sshAuthResponse{Href: "real"}

	e := Endpoint{
		SSHMetadata: sshp.SSHMetadata{
			UserAndHost: "userandhost",
			Port:        "1",
			Path:        "path",
		},
	}

	res, err := cache.Resolve(e, "post")
	assert.Nil(t, err)
	assert.Equal(t, "cache", res.Href)
}

func TestSSHCacheResolveFromCacheWithFutureExpiresIn(t *testing.T) {
	ssh := newFakeResolver()
	cache := withSSHCache(ssh).(*sshCache)
	cache.endpoints["userandhost//1//path//post"] = &sshAuthResponse{
		Href:      "cache",
		ExpiresIn: 60 * 60,
		createdAt: time.Now(),
	}
	ssh.responses["userandhost"] = sshAuthResponse{Href: "real"}

	e := Endpoint{
		SSHMetadata: sshp.SSHMetadata{
			UserAndHost: "userandhost",
			Port:        "1",
			Path:        "path",
		},
	}

	res, err := cache.Resolve(e, "post")
	assert.Nil(t, err)
	assert.Equal(t, "cache", res.Href)
}

func TestSSHCacheResolveFromCacheWithPastExpiresAt(t *testing.T) {
	ssh := newFakeResolver()
	cache := withSSHCache(ssh).(*sshCache)
	cache.endpoints["userandhost//1//path//post"] = &sshAuthResponse{
		Href:      "cache",
		ExpiresAt: time.Now().Add(time.Duration(-1) * time.Hour),
		createdAt: time.Now(),
	}
	ssh.responses["userandhost"] = sshAuthResponse{Href: "real"}

	e := Endpoint{
		SSHMetadata: sshp.SSHMetadata{
			UserAndHost: "userandhost",
			Port:        "1",
			Path:        "path",
		},
	}

	res, err := cache.Resolve(e, "post")
	assert.Nil(t, err)
	assert.Equal(t, "real", res.Href)
}

func TestSSHCacheResolveFromCacheWithPastExpiresIn(t *testing.T) {
	ssh := newFakeResolver()
	cache := withSSHCache(ssh).(*sshCache)
	cache.endpoints["userandhost//1//path//post"] = &sshAuthResponse{
		Href:      "cache",
		ExpiresIn: -60 * 60,
		createdAt: time.Now(),
	}
	ssh.responses["userandhost"] = sshAuthResponse{Href: "real"}

	e := Endpoint{
		SSHMetadata: sshp.SSHMetadata{
			UserAndHost: "userandhost",
			Port:        "1",
			Path:        "path",
		},
	}

	res, err := cache.Resolve(e, "post")
	assert.Nil(t, err)
	assert.Equal(t, "real", res.Href)
}

func TestSSHCacheResolveFromCacheWithAmbiguousExpirationInfo(t *testing.T) {
	ssh := newFakeResolver()
	cache := withSSHCache(ssh).(*sshCache)
	cache.endpoints["userandhost//1//path//post"] = &sshAuthResponse{
		Href:      "cache",
		ExpiresIn: 60 * 60,
		ExpiresAt: time.Now().Add(-1 * time.Hour),
		createdAt: time.Now(),
	}
	ssh.responses["userandhost"] = sshAuthResponse{Href: "real"}

	e := Endpoint{
		SSHMetadata: sshp.SSHMetadata{
			UserAndHost: "userandhost",
			Port:        "1",
			Path:        "path",
		},
	}

	res, err := cache.Resolve(e, "post")
	assert.Nil(t, err)
	assert.Equal(t, "cache", res.Href)
}

func TestSSHCacheResolveWithoutError(t *testing.T) {
	ssh := newFakeResolver()
	cache := withSSHCache(ssh).(*sshCache)

	assert.Equal(t, 0, len(cache.endpoints))

	ssh.responses["userandhost"] = sshAuthResponse{Href: "real"}

	e := Endpoint{
		SSHMetadata: sshp.SSHMetadata{
			UserAndHost: "userandhost",
			Port:        "1",
			Path:        "path",
		},
	}

	res, err := cache.Resolve(e, "post")
	assert.Nil(t, err)
	assert.Equal(t, "real", res.Href)

	assert.Equal(t, 1, len(cache.endpoints))
	cacheres, ok := cache.endpoints["userandhost//1//path//post"]
	assert.True(t, ok)
	assert.NotNil(t, cacheres)
	assert.Equal(t, "real", cacheres.Href)

	delete(ssh.responses, "userandhost")
	res2, err := cache.Resolve(e, "post")
	assert.Nil(t, err)
	assert.Equal(t, "real", res2.Href)
}

func TestSSHCacheResolveWithError(t *testing.T) {
	ssh := newFakeResolver()
	cache := withSSHCache(ssh).(*sshCache)

	assert.Equal(t, 0, len(cache.endpoints))

	ssh.responses["userandhost"] = sshAuthResponse{Message: "resolve error", Href: "real"}

	e := Endpoint{
		SSHMetadata: sshp.SSHMetadata{
			UserAndHost: "userandhost",
			Port:        "1",
			Path:        "path",
		},
	}

	res, err := cache.Resolve(e, "post")
	assert.NotNil(t, err)
	assert.Equal(t, "real", res.Href)

	assert.Equal(t, 0, len(cache.endpoints))
	delete(ssh.responses, "userandhost")
	res2, err := cache.Resolve(e, "post")
	assert.Nil(t, err)
	assert.Equal(t, "", res2.Href)
}

func TestSSHCacheResolvePreservesTransfers(t *testing.T) {
	ssh := newFakeResolver()
	cache := withSSHCache(ssh).(*sshCache)

	ssh.responses["host"] = sshAuthResponse{
		Href: "https://lfs.example.com",
		Transfers: []SSHAdvertisedTransfer{
			{Name: "desync", Config: map[string]interface{}{"stores": []interface{}{"s3://bucket"}}},
			{Name: "basic"},
		},
	}

	e := Endpoint{
		SSHMetadata: sshp.SSHMetadata{UserAndHost: "host", Port: "22", Path: "repo"},
	}

	// First resolve populates the cache.
	res, err := cache.Resolve(e, "download")
	assert.Nil(t, err)
	assert.Equal(t, 2, len(res.Transfers))
	assert.Equal(t, "desync", res.Transfers[0].Name)
	assert.Equal(t, "basic", res.Transfers[1].Name)

	// Second resolve hits the cache — transfers must still be there.
	delete(ssh.responses, "host")
	res2, err := cache.Resolve(e, "download")
	assert.Nil(t, err)
	assert.Equal(t, 2, len(res2.Transfers))
	assert.Equal(t, "desync", res2.Transfers[0].Name)
	assert.NotNil(t, res2.Transfers[0].Config)
}

func TestSSHAdvertisedTransfersNoSSH(t *testing.T) {
	c := &Client{SSH: newFakeResolver()}
	e := Endpoint{} // no SSH metadata
	assert.Nil(t, c.SSHAdvertisedTransfers(e, "download"))
}

func TestSSHAdvertisedTransfersWithTransfers(t *testing.T) {
	ssh := newFakeResolver()
	ssh.responses["host"] = sshAuthResponse{
		Transfers: []SSHAdvertisedTransfer{
			{Name: "custom1"},
			{Name: "basic"},
		},
	}
	c := &Client{SSH: withSSHCache(ssh)}
	e := Endpoint{
		SSHMetadata: sshp.SSHMetadata{UserAndHost: "host", Port: "22", Path: "repo"},
	}

	ts := c.SSHAdvertisedTransfers(e, "download")
	assert.Equal(t, 2, len(ts))
	assert.Equal(t, "custom1", ts[0].Name)
}

func TestSSHAdvertisedTransfersResolverError(t *testing.T) {
	ssh := newFakeResolver()
	ssh.responses["host"] = sshAuthResponse{Message: "connection refused"}
	c := &Client{SSH: withSSHCache(ssh)}
	e := Endpoint{
		SSHMetadata: sshp.SSHMetadata{UserAndHost: "host", Port: "22", Path: "repo"},
	}

	assert.Nil(t, c.SSHAdvertisedTransfers(e, "download"))
}

func TestInjectSSHAuthResponse(t *testing.T) {
	ssh := newFakeResolver()
	c := &Client{SSH: withSSHCache(ssh)}
	e := Endpoint{
		SSHMetadata: sshp.SSHMetadata{UserAndHost: "host", Port: "22", Path: "repo"},
	}

	transfers := []SSHAdvertisedTransfer{
		{Name: "desync", Config: map[string]interface{}{"key": "value"}},
	}
	c.InjectSSHAuthResponse(e, "download", "https://lfs.example.com", map[string]string{"Auth": "token"}, transfers, 3600)

	// Now Resolve should return the injected data.
	res, err := c.SSH.Resolve(e, "download")
	assert.Nil(t, err)
	assert.Equal(t, "https://lfs.example.com", res.Href)
	assert.Equal(t, "token", res.Header["Auth"])
	assert.Equal(t, 1, len(res.Transfers))
	assert.Equal(t, "desync", res.Transfers[0].Name)
}

func TestSSHAuthResponseUnmarshalTransfers(t *testing.T) {
	jsonData := `{
		"href": "https://lfs.example.com",
		"header": {"Authorization": "Bearer tok"},
		"expires_in": 3600,
		"transfers": [
			{"name": "desync", "config": {"stores": ["s3://bucket"], "chunk-size": "16:64:256"}},
			{"name": "basic"},
			{"name": "ssh"}
		]
	}`

	var res sshAuthResponse
	err := json.Unmarshal([]byte(jsonData), &res)
	assert.Nil(t, err)
	assert.Equal(t, "https://lfs.example.com", res.Href)
	assert.Equal(t, "Bearer tok", res.Header["Authorization"])
	assert.Equal(t, 3600, res.ExpiresIn)
	assert.Equal(t, 3, len(res.Transfers))
	assert.Equal(t, "desync", res.Transfers[0].Name)
	assert.NotNil(t, res.Transfers[0].Config)
	assert.Equal(t, "basic", res.Transfers[1].Name)
	assert.Nil(t, res.Transfers[1].Config)
	assert.Equal(t, "ssh", res.Transfers[2].Name)
}

func TestSSHAuthResponseUnmarshalNoTransfers(t *testing.T) {
	jsonData := `{"href": "https://lfs.example.com", "header": {}}`

	var res sshAuthResponse
	err := json.Unmarshal([]byte(jsonData), &res)
	assert.Nil(t, err)
	assert.Nil(t, res.Transfers)
}

func newFakeResolver() *fakeResolver {
	return &fakeResolver{responses: make(map[string]sshAuthResponse)}
}

type fakeResolver struct {
	responses map[string]sshAuthResponse
}

func (r *fakeResolver) Resolve(e Endpoint, method string) (sshAuthResponse, error) {
	res := r.responses[e.SSHMetadata.UserAndHost]
	var err error
	if len(res.Message) > 0 {
		err = errors.New(res.Message)
	}

	res.createdAt = time.Now()

	return res, err
}
