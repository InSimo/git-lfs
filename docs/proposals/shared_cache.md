# Shared LFS object cache proposal

## Problem

Git LFS stores all objects in a per-repository directory (`.git/lfs/objects/`).
The `lfs.storage` setting allows multiple repositories to share a single storage
directory, but this creates a safety problem: `git lfs prune` cannot determine
which repositories depend on which objects, so pruning risks data loss from
repositories that have not yet pushed their objects to a remote.

For users with many clones of the same or related repositories (e.g., CI workers,
developers working on forks), significant disk space is wasted storing duplicate
copies of the same LFS objects.

## Design

The solution separates LFS objects into two tiers:

1. **Per-repository storage** (`.git/lfs/objects/`): Objects created locally
   through `git add`. These may not yet be on any remote server and are not safe
   to remove until pushed.

2. **Shared cache** (`lfs.cachedir`): Objects downloaded from remote servers.
   Every object in this directory came from a remote and can be re-downloaded,
   making it always safe to evict.

### Object lifecycle

**Locally created objects** (`git add` / clean filter):
```
working tree -> clean filter -> per-repo .git/lfs/objects/
```

**Downloaded objects** (checkout / fetch / pull):
```
remote server -> shared cache lfs.cachedir/objects/
```

**After push** (when `lfs.cachetransferonpush` is enabled):
```
per-repo .git/lfs/objects/ -> push to remote -> move to shared cache
```

### Object lookup

When Git LFS needs to read an object (smudge, upload, etc.), it checks:
1. Per-repository storage first
2. Shared cache second
3. Remote server (download) if not found locally

This priority ensures that locally-created objects (which may have been modified
and not yet pushed) always take precedence.

### Cache safety

The shared cache is always safe to prune or evict entirely because:

- Every object in the cache was either downloaded from a remote server or moved
  there after a successful push.
- Git LFS already handles missing objects gracefully:
  - `git status` and `git diff` do not read LFS object files (they work with
    pointer blobs in the git object database).
  - `git add` reads from the working tree, not LFS storage.
  - The smudge filter writes the pointer back when an object is missing and
    reports "content not local, use fetch to download."
  - Files already checked out in the working tree are unaffected by cache
    eviction.

The only consequence of cache eviction is that checkout or restore operations
may need to re-download objects from the remote, which is the same behavior as
`git lfs install --skip-smudge` followed by `git lfs pull`.

### Per-repository prune

`git lfs prune` operates only on per-repository storage and does not touch the
shared cache. This is correct because:

- The per-repo prune logic (retain unpushed, recent refs, worktrees, stash)
  only applies to objects that might not be on a remote yet.
- Cache objects are, by definition, already on a remote.

### Interaction with existing features

**`lfs.storage`**: The shared cache is independent of `lfs.storage`. When both
are set, `lfs.storage` controls where locally-created objects go, and
`lfs.cachedir` controls where downloads go.

**Reference directories** (`GIT_ALTERNATE_OBJECT_DIRECTORIES`,
`.git/objects/info/alternates`): The existing `LinkOrCopyFromReference`
mechanism copies objects from alternates into per-repo storage. This is correct
for `git clone --reference` where the referenced repo may contain unpushed
objects. The shared cache is a separate, complementary mechanism that reads
directly from the cache without copying.

## Configuration

### `lfs.cachedir`

Absolute path to a shared cache directory for downloaded LFS objects. Multiple
repositories may share the same cache directory. When not set, all objects are
stored in per-repository storage as before.

The cache uses the same directory layout as per-repo storage:
```
lfs.cachedir/
  objects/
    ab/
      cd/
        abcd1234...  (full OID)
  tmp/               (download temp files)
```

### `lfs.cachetransferonpush`

Boolean, default `false`. When `true` and `lfs.cachedir` is set, objects that
are successfully pushed to a remote are moved from per-repo storage into the
shared cache. This is useful for CI workers that continuously push data and
would otherwise accumulate unbounded per-repo storage.

## Local clones

When a repository using `lfs.cachedir` is cloned locally (`git clone --local`,
`--shared`, or `--reference`), two mechanisms ensure the new clone can access
cached objects:

1. **Alternate discovery:** Git creates an alternates file pointing to the
   source repo's objects. Git LFS reads the source repo's `lfs.cachedir`
   config and adds its objects directory to the reference dirs, allowing
   `LinkOrCopyFromReference` to find and copy cached objects into the new
   clone's per-repo storage.

2. **Config propagation:** On the first git-lfs command in the new clone,
   if `lfs.cachedir` is not already configured, git-lfs reads the source
   repo's setting from the alternates and sets it in the new clone's local
   git config. This gives the new clone full shared cache support
   permanently.

These mechanisms work automatically and require no manual configuration.

## Concurrent access

Multiple processes may read from and write to the shared cache simultaneously.
Safety is ensured by:

- Downloads use a temporary file in the cache's `tmp/` directory, then atomically
  rename to the final location. If two processes download the same object, the
  second rename either succeeds (overwriting with identical content) or silently
  succeeds if the file already exists.
- The cache temp directory is on the same filesystem as the cache objects
  directory, ensuring `os.Rename` is atomic.
- Reads are naturally safe since LFS objects are immutable.
