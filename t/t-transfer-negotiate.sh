#!/usr/bin/env bash

. "$(dirname "$0")/testlib.sh"

# This test exercises the SSH transfer negotiation protocol extensions:
# 1. Push LFS files via scutiger's git-lfs-transfer (pure SSH protocol)
# 2. Clone and pull those files via lfs-folderstore (custom transfer agent)
#    that is auto-configured through the negotiate protocol — the server
#    advertises "folderstore" as a preferred transfer, and the client
#    automatically selects it and receives the folder path via the
#    authenticate command.
#
# This mirrors a real scenario: LFS files on a NAS, SSH server uses
# git-lfs-transfer, but clients with lfs-folderstore can access the NAS
# directly instead of relaying through SSH.

setup_negotiate() {
  setup_pure_ssh

  # Check that lfs-folderstore is available
  if ! command -v lfs-folderstore >/dev/null 2>&1
  then
    echo "No lfs-folderstore.  Skipping..."
    exit 0
  fi

  # Create git-lfs-authenticate script next to git-lfs-transfer.
  # It simply outputs the contents of <repo>/.lfs-authenticate.json.
  local bindir="$ROOTDIR/t/scutiger/bin"
  cat > "$bindir/git-lfs-authenticate" <<'AUTHSCRIPT'
#!/bin/sh
cat "$1/.lfs-authenticate.json" 2>/dev/null || echo '{}'
AUTHSCRIPT
  chmod +x "$bindir/git-lfs-authenticate"
}

begin_test "transfer negotiation: push via SSH, pull via folderstore"
(
  set -e

  setup_negotiate

  reponame="negotiate-folderstore"
  setup_remote_repo "$reponame"

  bare_repo="$(canonical_path "$REMOTEDIR/$reponame.git")"

  # Write .lfs-authenticate.json in the bare repo.
  # This tells clients: prefer "folderstore" transfer (with a config
  # pointing to the bare repo's LFS objects directory), fall back to "ssh".
  objects_dir="$bare_repo/lfs/objects"
  cat > "$bare_repo/.lfs-authenticate.json" <<AUTHJSON
{
  "transfers": [
    {"name": "folderstore", "config": {"path": "$objects_dir"}},
    {"name": "ssh"}
  ]
}
AUTHJSON

  # First: push LFS files via SSH (using scutiger's git-lfs-transfer).
  clone_repo "$reponame" push-work
  sshurl=$(ssh_remote "$reponame")
  git config lfs.url "$sshurl"
  git config --global lfs.ssh.autoMultiplex true

  git lfs track "*.dat"
  printf "hello from negotiate test" > file1.dat
  printf "second file content here" > file2.dat
  git add .gitattributes file1.dat file2.dat
  git commit -m "add LFS files"

  GIT_TRACE=1 git push origin main >push.log 2>&1
  # Verify push used SSH transfer protocol
  grep "git-lfs-transfer" push.log

  # Verify objects exist in the bare repo
  oid1=$(calc_oid "hello from negotiate test")
  assert_remote_object "$reponame" "$oid1" 25

  # Second: clone with folderstore as custom transfer agent.
  # Register the folderstore adapter but do NOT set standalonetransferagent.
  # The auto-negotiation should select it automatically.
  cd "$TRASHDIR"
  git clone "$sshurl" pull-work 2>&1 | tee clone.log
  cd pull-work
  git config lfs.url "$sshurl"
  git config --global lfs.ssh.autoMultiplex true
  git config lfs.customtransfer.folderstore.path lfs-folderstore
  git config lfs.customtransfer.folderstore.direction download

  # Remove any locally cached LFS objects from the clone
  rm -rf .git/lfs/objects

  # Pull LFS files — should auto-negotiate folderstore transfer
  GIT_TRACE=1 GIT_TRANSFER_TRACE=1 git lfs pull 2>&1 | tee pull.log
  [ ${PIPESTATUS[0]} = "0" ]

  # Verify the files were downloaded correctly
  [ "hello from negotiate test" = "$(cat file1.dat)" ]
  [ "second file content here" = "$(cat file2.dat)" ]

  # Verify folderstore was used via auto-negotiation
  grep "auto-negotiated standalone transfer agent" pull.log

  # Verify pipelined mode was negotiated
  grep "pipelined" pull.log
)
end_test

begin_test "transfer negotiation: shared cache with folderstore"
(
  set -e

  setup_negotiate

  reponame="negotiate-cache"
  setup_remote_repo "$reponame"

  bare_repo="$(canonical_path "$REMOTEDIR/$reponame.git")"
  objects_dir="$bare_repo/lfs/objects"
  cat > "$bare_repo/.lfs-authenticate.json" <<AUTHJSON
{
  "transfers": [
    {"name": "folderstore", "config": {"path": "$objects_dir"}},
    {"name": "ssh"}
  ]
}
AUTHJSON

  # Push initial LFS files via SSH
  sshurl=$(ssh_remote "$reponame")
  cd "$TRASHDIR"
  git init cache-push
  cd cache-push
  git remote add origin "$sshurl"
  git config --global lfs.ssh.autoMultiplex true

  git lfs track "*.dat"
  printf "original content" > orig.dat
  git add .gitattributes orig.dat
  git commit -m "add orig"

  git push origin main 2>&1

  oid_orig=$(calc_oid "original content")

  # ----------------------------------------------------------------
  # Clone via SSH, then reconfigure to use shared cache + folderstore
  # ----------------------------------------------------------------
  cd "$TRASHDIR"
  cachedir="$TRASHDIR/shared-lfs-cache"
  mkdir -p "$cachedir"

  # Clone via SSH — initial LFS objects go to per-repo via scutiger
  git clone "$sshurl" cache-client 2>&1
  cd cache-client
  git config --global lfs.ssh.autoMultiplex true
  git config lfs.customtransfer.folderstore.path lfs-folderstore
  git config lfs.customtransfer.folderstore.direction download
  git config lfs.cachedir "$cachedir"

  # Verify initial clone put objects in per-repo (no cache configured yet)
  repo_obj=".git/lfs/objects/${oid_orig:0:2}/${oid_orig:2:2}/$oid_orig"
  [ -f "$repo_obj" ]

  # Now remove per-repo objects to force re-fetch from cache/folderstore
  rm -rf .git/lfs/objects

  # Pull — downloads should go to the cache, not per-repo storage
  GIT_TRACE=1 GIT_TRANSFER_TRACE=1 git lfs pull 2>&1 | tee pull-cache.log
  [ ${PIPESTATUS[0]} = "0" ]

  # Verify file content
  [ "original content" = "$(cat orig.dat)" ]

  # Verify the re-fetched object is in the cache
  cache_obj="$cachedir/objects/${oid_orig:0:2}/${oid_orig:2:2}/$oid_orig"
  [ -f "$cache_obj" ]

  # Verify the object is NOT in per-repo storage (should only be in cache)
  repo_obj=".git/lfs/objects/${oid_orig:0:2}/${oid_orig:2:2}/$oid_orig"
  [ ! -f "$repo_obj" ]

  # ----------------------------------------------------------------
  # New LFS object via git add should go to per-repo storage (NOT cache)
  # ----------------------------------------------------------------
  printf "locally added content" > local.dat
  git add local.dat
  git commit -m "add local"

  oid_local=$(calc_oid "locally added content")
  local_obj=".git/lfs/objects/${oid_local:0:2}/${oid_local:2:2}/$oid_local"
  [ -f "$local_obj" ]

  cache_local="$cachedir/objects/${oid_local:0:2}/${oid_local:2:2}/$oid_local"
  [ ! -f "$cache_local" ]

  # ----------------------------------------------------------------
  # Push WITHOUT cachetransferonpush — object stays in per-repo
  # ----------------------------------------------------------------
  GIT_TRACE=1 git push origin main 2>&1 | tee push-cache.log
  [ ${PIPESTATUS[0]} = "0" ]

  # After push, local object should still be in per-repo (not moved to cache)
  [ -f "$local_obj" ]
  [ ! -f "$cache_local" ]

  # ----------------------------------------------------------------
  # Enable cachetransferonpush, add+push another file — should move to cache
  # ----------------------------------------------------------------
  git config lfs.cachetransferonpush true

  printf "will move to cache" > moveme.dat
  git add moveme.dat
  git commit -m "add moveme"

  oid_move=$(calc_oid "will move to cache")
  move_local=".git/lfs/objects/${oid_move:0:2}/${oid_move:2:2}/$oid_move"
  [ -f "$move_local" ]

  GIT_TRACE=1 git push origin main 2>&1 | tee push-cache2.log
  [ ${PIPESTATUS[0]} = "0" ]

  # After push with cachetransferonpush, object should be in cache
  # and removed from per-repo storage
  move_cache="$cachedir/objects/${oid_move:0:2}/${oid_move:2:2}/$oid_move"
  [ -f "$move_cache" ]
  [ ! -f "$move_local" ]
)
end_test

begin_test "transfer negotiation: HTTP clone with auto-negotiated folderstore"
(
  set -e

  setup_negotiate

  reponame="negotiate-http"
  setup_remote_repo "$reponame"

  bare_repo="$(canonical_path "$REMOTEDIR/$reponame.git")"
  objects_dir="$bare_repo/lfs/objects"

  # Push LFS files via SSH so they're stored on disk
  sshurl=$(ssh_remote "$reponame")
  cd "$TRASHDIR"
  git init http-push
  cd http-push
  git remote add origin "$sshurl"
  git config --global lfs.ssh.autoMultiplex true

  git lfs track "*.dat"
  printf "http test content" > httpfile.dat
  git add .gitattributes httpfile.dat
  git commit -m "add file"

  git push origin main 2>&1

  oid_http=$(calc_oid "http test content")

  # Place .lfs-authenticate.json in the bare repo for the HTTP server to read
  cat > "$bare_repo/.lfs-authenticate.json" <<AUTHJSON
{
  "transfers": [
    {"name": "folderstore", "config": {"path": "$objects_dir"}},
    {"name": "basic"}
  ]
}
AUTHJSON

  # Clone via HTTP with folderstore + cachedir configured.
  # Use -c to set config before the smudge filter runs during checkout.
  cd "$TRASHDIR"
  cachedir="$TRASHDIR/http-lfs-cache"
  mkdir -p "$cachedir"

  git clone \
    -c lfs.customtransfer.folderstore.path=lfs-folderstore \
    -c lfs.customtransfer.folderstore.direction=download \
    -c lfs.cachedir="$cachedir" \
    "$GITSERVER/$reponame" http-client 2>&1 | tee http-clone.log
  cd http-client

  # Verify the file was checked out correctly
  [ "http test content" = "$(cat httpfile.dat)" ]

  # Verify the object is in the cache (fetched via folderstore, not HTTP basic)
  cache_obj="$cachedir/objects/${oid_http:0:2}/${oid_http:2:2}/$oid_http"
  [ -f "$cache_obj" ]
)
end_test
