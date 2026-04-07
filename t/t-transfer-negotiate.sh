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
