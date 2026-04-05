package fs

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testOid() string {
	h := sha256.Sum256([]byte("test content"))
	return hex.EncodeToString(h[:])
}

func TestHasCache(t *testing.T) {
	fs := &Filesystem{}
	assert.False(t, fs.HasCache())

	fs.CacheDir = "/tmp/lfs-cache"
	assert.True(t, fs.HasCache())
}

func TestCacheObjectPath(t *testing.T) {
	tmp := t.TempDir()
	fs := &Filesystem{
		CacheDir:  tmp,
		repoPerms: 0644,
	}

	oid := testOid()
	path, err := fs.CacheObjectPath(oid)
	require.NoError(t, err)

	expected := filepath.Join(tmp, "objects", oid[0:2], oid[2:4], oid)
	assert.Equal(t, expected, path)

	// Directory should have been created
	dir := filepath.Dir(path)
	_, err = os.Stat(dir)
	assert.NoError(t, err)
}

func TestCacheObjectPathShortOid(t *testing.T) {
	fs := &Filesystem{CacheDir: "/tmp"}
	_, err := fs.CacheObjectPath("ab")
	assert.Error(t, err)
}

func TestCacheObjectPathEmptySHA(t *testing.T) {
	fs := &Filesystem{CacheDir: "/tmp"}
	path, err := fs.CacheObjectPath(EmptyObjectSHA256)
	require.NoError(t, err)
	assert.Equal(t, os.DevNull, path)
}

func TestCacheObjectPathname(t *testing.T) {
	fs := &Filesystem{CacheDir: "/tmp/lfs-cache"}
	oid := testOid()
	path := fs.CacheObjectPathname(oid)
	expected := filepath.Join("/tmp/lfs-cache", "objects", oid[0:2], oid[2:4], oid)
	assert.Equal(t, expected, path)
}

func TestCacheObjectPathnameEmptySHA(t *testing.T) {
	fs := &Filesystem{CacheDir: "/tmp"}
	path := fs.CacheObjectPathname(EmptyObjectSHA256)
	assert.Equal(t, os.DevNull, path)
}

func TestObjectExistsInCache(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	cacheDir := filepath.Join(tmp, "cache")

	fs := &Filesystem{
		LFSStorageDir: repoDir,
		CacheDir:      cacheDir,
		repoPerms:     0644,
	}

	oid := testOid()
	content := []byte("test content for cache")
	size := int64(len(content))

	// Object not in either location
	assert.False(t, fs.ObjectExists(oid, size))

	// Place object in cache only
	cachePath, err := fs.CacheObjectPath(oid)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cachePath, content, 0644))

	// Should be found via cache
	assert.True(t, fs.ObjectExists(oid, size))

	// Wrong size should not match
	assert.False(t, fs.ObjectExists(oid, size+1))
}

func TestObjectExistsPreferRepo(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	cacheDir := filepath.Join(tmp, "cache")

	fs := &Filesystem{
		LFSStorageDir: repoDir,
		CacheDir:      cacheDir,
		repoPerms:     0644,
	}

	oid := testOid()
	content := []byte("test content for repo")
	size := int64(len(content))

	// Place object in per-repo storage
	repoPath, err := fs.ObjectPath(oid)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(repoPath, content, 0644))

	// Should be found in per-repo (no cache check needed)
	assert.True(t, fs.ObjectExists(oid, size))
}

func TestObjectExistsNoCacheConfigured(t *testing.T) {
	tmp := t.TempDir()

	fs := &Filesystem{
		LFSStorageDir: tmp,
		repoPerms:     0644,
	}

	oid := testOid()
	assert.False(t, fs.ObjectExists(oid, 100))
	assert.False(t, fs.HasCache())
}

func TestObjectReadPath(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	cacheDir := filepath.Join(tmp, "cache")

	fs := &Filesystem{
		LFSStorageDir: repoDir,
		CacheDir:      cacheDir,
		repoPerms:     0644,
	}

	oid := testOid()
	content := []byte("test content")

	// Neither location has the object
	assert.Equal(t, "", fs.ObjectReadPath(oid))

	// Place in cache only
	cachePath, err := fs.CacheObjectPath(oid)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cachePath, content, 0644))

	assert.Equal(t, cachePath, fs.ObjectReadPath(oid))

	// Place in per-repo too — per-repo should win
	repoPath, err := fs.ObjectPath(oid)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(repoPath, content, 0644))

	assert.Equal(t, repoPath, fs.ObjectReadPath(oid))
}

func TestObjectReadPathNoCache(t *testing.T) {
	tmp := t.TempDir()

	fs := &Filesystem{
		LFSStorageDir: tmp,
		repoPerms:     0644,
	}

	oid := testOid()
	content := []byte("test content")

	// No object anywhere
	assert.Equal(t, "", fs.ObjectReadPath(oid))

	// Place in per-repo
	repoPath, err := fs.ObjectPath(oid)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(repoPath, content, 0644))

	assert.Equal(t, repoPath, fs.ObjectReadPath(oid))
}

func TestCacheTempDir(t *testing.T) {
	tmp := t.TempDir()
	fs := &Filesystem{
		CacheDir:  tmp,
		repoPerms: 0644,
	}

	tempDir := fs.CacheTempDir()
	expected := filepath.Join(tmp, "tmp")
	assert.Equal(t, expected, tempDir)

	// Directory should exist
	info, err := os.Stat(tempDir)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}

func TestCacheObjectDir(t *testing.T) {
	tmp := t.TempDir()
	fs := &Filesystem{
		CacheDir:  tmp,
		repoPerms: 0644,
	}

	objDir := fs.CacheObjectDir()
	expected := filepath.Join(tmp, "objects")
	assert.Equal(t, expected, objDir)

	// Directory should exist
	info, err := os.Stat(objDir)
	require.NoError(t, err)
	assert.True(t, info.IsDir())

	// Second call should return cached value
	assert.Equal(t, expected, fs.CacheObjectDir())
}

func TestNewWithCacheDir(t *testing.T) {
	tmp := t.TempDir()
	gitDir := filepath.Join(tmp, ".git")
	require.NoError(t, os.MkdirAll(gitDir, 0755))

	cacheDir := filepath.Join(tmp, "shared-cache")

	env := &testEnv{}
	fs := New(env, gitDir, tmp, "", cacheDir, 0, 0, 0644)

	assert.True(t, fs.HasCache())
	assert.Equal(t, cacheDir, fs.CacheDir)
}

func TestNewWithoutCacheDir(t *testing.T) {
	tmp := t.TempDir()
	gitDir := filepath.Join(tmp, ".git")
	require.NoError(t, os.MkdirAll(gitDir, 0755))

	env := &testEnv{}
	fs := New(env, gitDir, tmp, "", "", 0, 0, 0644)

	assert.False(t, fs.HasCache())
	assert.Equal(t, "", fs.CacheDir)
}

func TestResolveCacheDirFromAlternate(t *testing.T) {
	tmp := t.TempDir()

	// Create a source repo structure with a git config that has lfs.cachedir
	sourceGitDir := filepath.Join(tmp, "source", ".git")
	sourceObjDir := filepath.Join(sourceGitDir, "objects")
	require.NoError(t, os.MkdirAll(sourceObjDir, 0755))

	cacheDir := filepath.Join(tmp, "shared-cache")
	cacheObjDir := filepath.Join(cacheDir, "objects")
	require.NoError(t, os.MkdirAll(cacheObjDir, 0755))

	// Write a git config with lfs.cachedir
	configContent := "[lfs]\n\tcachedir = " + cacheDir + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(sourceGitDir, "config"), []byte(configContent), 0644))

	// resolveCacheDirFromAlternate should find the cache objects dir
	dir, ok := resolveCacheDirFromAlternate(sourceObjDir)
	assert.True(t, ok)
	assert.Equal(t, cacheObjDir, dir)
}

func TestResolveCacheDirFromAlternateNoConfig(t *testing.T) {
	tmp := t.TempDir()

	sourceGitDir := filepath.Join(tmp, "source", ".git")
	sourceObjDir := filepath.Join(sourceGitDir, "objects")
	require.NoError(t, os.MkdirAll(sourceObjDir, 0755))

	// Write a git config without lfs.cachedir
	configContent := "[core]\n\tbare = false\n"
	require.NoError(t, os.WriteFile(filepath.Join(sourceGitDir, "config"), []byte(configContent), 0644))

	_, ok := resolveCacheDirFromAlternate(sourceObjDir)
	assert.False(t, ok)
}

func TestResolveCacheDirFromAlternateNoCacheDir(t *testing.T) {
	tmp := t.TempDir()

	sourceGitDir := filepath.Join(tmp, "source", ".git")
	sourceObjDir := filepath.Join(sourceGitDir, "objects")
	require.NoError(t, os.MkdirAll(sourceObjDir, 0755))

	// Config points to a cache dir that doesn't exist
	configContent := "[lfs]\n\tcachedir = /nonexistent/cache\n"
	require.NoError(t, os.WriteFile(filepath.Join(sourceGitDir, "config"), []byte(configContent), 0644))

	_, ok := resolveCacheDirFromAlternate(sourceObjDir)
	assert.False(t, ok)
}

func TestResolveReferenceDirsWithCacheAlternate(t *testing.T) {
	tmp := t.TempDir()

	// Source repo with cache configured
	sourceGitDir := filepath.Join(tmp, "source", ".git")
	sourceObjDir := filepath.Join(sourceGitDir, "objects")
	require.NoError(t, os.MkdirAll(sourceObjDir, 0755))

	cacheDir := filepath.Join(tmp, "shared-cache")
	cacheObjDir := filepath.Join(cacheDir, "objects")
	require.NoError(t, os.MkdirAll(cacheObjDir, 0755))

	configContent := "[lfs]\n\tcachedir = " + cacheDir + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(sourceGitDir, "config"), []byte(configContent), 0644))

	// Clone repo with alternates pointing to source
	cloneGitDir := filepath.Join(tmp, "clone", ".git")
	cloneObjDir := filepath.Join(cloneGitDir, "objects", "info")
	require.NoError(t, os.MkdirAll(cloneObjDir, 0755))

	alternatesContent := sourceObjDir + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(cloneObjDir, "alternates"), []byte(alternatesContent), 0644))

	env := &testEnv{}
	refs := resolveReferenceDirs(env, cloneGitDir)

	// Should include the source repo's cache objects dir
	assert.Contains(t, refs, cacheObjDir)
}

type testEnv struct{}

func (e *testEnv) Get(key string) (string, bool) {
	return "", false
}
