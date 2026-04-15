# Custom transfer negotiation and server-provided configuration

## Problem

Custom transfer agents (like desync or lfs-folderstore) must be manually
configured on every client with `lfs.standalonetransferagent` and
`lfs.customtransfer.<name>.*` settings, repeated for each repository.
There is no way for the server to advertise which custom transfers it
supports, or to provide the runtime configuration the agent needs (store
URLs, credentials, chunk sizes, etc.).

While the HTTP Batch API supports basic transfer negotiation (client
sends a `transfers` list, server picks one), it currently cannot carry
agent-specific configuration without replicating it many times as
"headers" for each individual object. The SSH protocol has no transfer
negotiation at all.

## Design

### `git-lfs-authenticate` response extension

The JSON response gains a `transfers` field: an ordered list of supported
transfers (most preferred first). Each entry has a `name` and optional
`config`:

```json
{
  "href": "https://lfs-server.com/repo",
  "header": {"Authorization": "Bearer ..."},
  "transfers": [
    {"name": "desync", "config": {"stores": [...], "chunk-size": "16:64:256"}},
    {"name": "basic"},
    {"name": "ssh"}
  ]
}
```

Two reserved names:

- `"basic"` — standard HTTP-based LFS transfer (uses `href`/`header`)
- `"ssh"` — native git-lfs-transfer SSH protocol

Custom transfers optionally carry a `config` field with agent-specific
configuration. The `config` is opaque to git-lfs and forwarded unchanged
to the agent's init message.

Clients select the first transfer they support. A client with the `desync`
agent installed picks it; without it, falls back to `basic`.

Backward compatible: old servers don't include `transfers`; old clients
ignore it.

### `git-lfs-transfer` protocol extension

During capability negotiation, the server advertises supported transfers:

```
version=1
transfers=desync,basic,ssh
locking
```

After completing version negotiation (`version 1`), the client may send a
new `authenticate` command instead of `batch`:

```
Client:  authenticate
         transfer=desync
         <flush-pkt>

Server:  status 200
         <delim-pkt>
         {"config":{...},"expires_in":86400}
         <flush-pkt>
```

The response is transfer-specific:

- For `basic`: `{"href":"...","header":{...},"expires_in":86400}`
- For custom agents: `{"config":{...},"expires_in":86400}`

The client caches this response (same expiration semantics as
`git-lfs-authenticate`), quits the SSH connection, and uses the custom agent.

Backward compatible: old servers don't include `transfers`; old clients
ignore it.

### Role of `ssh` in the transfers list

The presence (or absence) of `"ssh"` in the list serves two purposes:

**Priority**: its position indicates whether the server prefers clients
to use the SSH transfer protocol or an alternative. A server that lists
`["desync", "ssh"]` prefers desync when available; a server that lists
`["ssh", "desync"]` prefers the SSH protocol.

**Capability advertisement**: `"ssh"` in the list indicates that the
server actually supports the SSH transfer protocol for data transfer
(batch, get-object, put-object). A server may implement
`git-lfs-transfer` solely as a negotiation endpoint without having
access to the LFS storage itself — for example, when the SSH server
is a gateway that delegates storage to a separate backend. Such a
server would omit `"ssh"` from the list, and clients should not issue
batch or transfer commands on the connection.

This distinction is especially relevant for `git-lfs-authenticate`:
new clients that see a `transfers` list without `"ssh"` know they
should not attempt to connect to `git-lfs-transfer` for data transfer.
Conversely, if `"ssh"` is present and selected, the client can
transition to `git-lfs-transfer` knowing it will work.

For `git-lfs-transfer`, the negotiation protocol is more efficient
than `git-lfs-authenticate` because the server only needs to provide
the config and credentials for the single transfer selected by the
client (via the `authenticate` command), rather than preparing them
for all supported options upfront.

### Agent init message

The custom transfer init message gains a `config` field:

```json
{"event": "init", ..., "config": {"stores": [...], "chunk-size": "16:64:256"}}
```

The agent uses this for remote store configuration, falling back to local
config (`lfs.customtransfer.<name>.args`) when `config` is absent. The agent
decides how to merge server and local settings.

## Client behavior

### Auto-discovery flow

In `newConcreteManifest()`, after registering custom adapters:

1. Skip if `lfs.standalonetransferagent` is explicitly configured.
2. **Path A** (`git-lfs-transfer` available, `sshtransfer=negotiate`): check
   `transfers=` capability. If a custom agent matches, call `authenticate`,
   cache the result, shut down SSH, use the agent.
3. **Path B** (no `git-lfs-transfer`): check `transfers` from
   `git-lfs-authenticate` response. If a custom agent matches, use it.

### `sshtransfer` mode interaction

- `negotiate` (default): full auto-discovery via both paths
- `always`: no auto-discovery — user explicitly chose SSH protocol
- `never`: auto-discovery via `git-lfs-authenticate` only (Path B)

## Why both `git-lfs-authenticate` and `git-lfs-transfer`?

Transfer negotiation is implemented in both SSH commands. This
duplication is intentional, for the following reasons:

**Avoiding a second SSH connection**: in the default `negotiate` mode,
the client connects to `git-lfs-transfer` first. If the server
advertises a custom transfer that the client supports, the
`authenticate` command within the same connection provides the config.
Without this, the client would need to close the SSH connection and
open a new one to call `git-lfs-authenticate` — an unnecessary round
trip.

**Not requiring `git-lfs-transfer` on the server**: adding transfer
negotiation only to `git-lfs-transfer` would force servers to implement
the SSH transfer protocol just to advertise custom transfers. Many
servers only implement `git-lfs-authenticate` (returning an HTTP
endpoint), and the `transfers` field in its JSON response is sufficient
for those deployments.

**Considered alternative — deprecating `git-lfs-authenticate`**: one
option would be to deprecate `git-lfs-authenticate` entirely and
introduce a `git-lfs-transfer` "version 2" where the SSH-native
transfer is only available if `ssh` appears in the `transfers`
capability (older clients would reject version 2 and fall back). But
this felt like an insufficient reason to introduce a new protocol
version. Servers that do not need the SSH transfer can simply not
implement `git-lfs-transfer` and rely on the `transfers` list in
`git-lfs-authenticate` for negotiating other options.

## HTTP Batch API extension

The same mechanism applies to HTTP-based LFS servers. The batch response
gains a `transfer_config` field alongside the existing `transfer` field:

```json
{
  "transfer": "folderstore",
  "transfer_config": {"path": "/mnt/nas/lfs/objects"},
  "objects": [...]
}
```

The server selects a custom transfer when the client's `transfers` list
includes one that the server supports. The `transfer_config` is forwarded
to the agent's init message, just like the SSH path.

## Why `config` instead of `args`

An alternative design would have the server inject command-line arguments
into the existing `lfs.customtransfer.<name>.args` setting. This would
work with existing agents without modification. However, this approach
has several drawbacks:

**Security**: the agent cannot distinguish server-controlled arguments
from locally-configured ones. A malicious or compromised server could
inject arguments that redirect local cache paths, overwrite files, or
alter behavior in ways the user did not intend. With a separate `config`
field, the agent knows exactly what comes from the server and can apply
appropriate trust boundaries — for example, accepting remote store URLs
from the server while keeping local cache paths under user control.

**Expressiveness**: command-line arguments are a flat string, limiting
the configuration to what a shell parser can handle. JSON `config`
supports nested structures, arrays, and typed values natively — better
suited for complex configurations like multiple store URLs, credential
maps, or chunk size tuples.

**Clarity**: agents designed for server-provided configuration can
document their `config` schema explicitly, rather than overloading
positional or flag-based argument parsing with server-injected values.

## Backward compatibility

- Old servers: no `transfers` field / no `transfers=` capability → client
  uses default behavior
- Old clients: ignore unknown `transfers` field / ignore `transfers=`
  capability → continue with SSH or basic protocol

## Security considerations

- Agent binary must be installed locally: the server provides config, not
  the binary
- Agent is aware of the configuration coming from the server vs the
  settings from the local user or system.

## Example use case: LFS on a shared NAS

A team uses an internal SSH git server where LFS files are stored on a
NAS mounted at `/mnt/nas/lfs/`. The server runs scutiger's
`git-lfs-transfer`, which reads and writes LFS objects directly on the
NAS. Clients without any custom agent use the standard SSH protocol —
all LFS traffic is relayed through the SSH server.

When clients install [`lfs-folderstore`](https://github.com/sinbad/lfs-folderstore)
and the server advertises it as a preferred transfer (via
`.lfs-authenticate.json` or the `git-lfs-transfer` `transfers=`
capability), the auto-negotiation kicks in. The server provides the NAS
path in the config, and lfs-folderstore accesses the files directly —
bypassing the SSH relay entirely.

This provides:

- **Compatibility**: clients without lfs-folderstore continue to work
  via the SSH protocol, with no configuration changes.
- **Efficiency**: clients with lfs-folderstore avoid the SSH relay,
  reducing load on the git server and potentially improving throughput
  for large files.
- **Zero per-repository configuration**: the NAS path is provided by the
  server automatically for every repository. Clients only need to install
  the agent binary once and configure its path globally
  (`lfs.customtransfer.folderstore.path`). If the NAS is mounted at
  different paths on different clients, the agent combines the
  server-provided relative path with a locally-configured mount point.

## Example use case: deduplication and compression with desync

For teams managing large binary assets (game assets, simulation data,
media production), the [desync](https://github.com/folbricht/desync)
project adds chunking, deduplication, and zstd compression on top of
Git LFS. In an
[experimental version](https://github.com/InSimo/desync/tree/insimo),
two tools integrate it with Git LFS:

- **git-lfs-transfer** (server-side): a drop-in replacement for the
  standard SSH transfer protocol that chunks LFS objects using desync's
  rolling hash, deduplicates identical chunks across all objects,
  compresses them with zstd, and stores them in any supported backend
  (S3, GCS, SFTP, local filesystem). On download, objects are reassembled
  from chunks and streamed to the client.

- **git-lfs-desync** (client-side): a custom transfer agent that
  performs the same chunking and deduplication on the client, uploading
  only new chunks and downloading only missing chunks. This provides
  network-level deduplication — when a file is modified, only the
  changed chunks are transferred.

With the transfer negotiation protocol, the server can advertise
"desync" as a preferred transfer and provide store URLs, chunk sizes,
and short-lived credentials (e.g., temporary S3/GCS access keys) in
the config. This is a significant security benefit: clients access
cloud storage directly without needing long-lived credentials stored
locally — the server issues scoped, time-limited credentials on each
operation, just as `git-lfs-authenticate` already does for HTTP-based
LFS access.

Clients with `git-lfs-desync` installed benefit from client-side
deduplication automatically. Clients without it fall back to the SSH
protocol, where `git-lfs-transfer` handles chunking server-side —
still benefiting from deduplicated storage, but without network-level
deduplication.

## Experimental implementations

Support for the transfer negotiation protocol extensions described in
this proposal is implemented in experimental versions for testing and
is pending submission upstream after this git-lfs proposal is approved,
for:

- [scutiger](https://github.com/bk2204/scutiger) `git-lfs-transfer` —
  extended to advertise the `transfers=` capability and handle the
  `authenticate` command. Transfer configuration is discovered in two
  ways: by running a `git-lfs-authenticate` command if present in the
  same directory as the binary, or by reading a `.lfs-authenticate.json`
  file directly from the git repository. The second method requires no
  additional scripts or commands — an administrator only needs to place
  a JSON file in the bare repository to enable transfer negotiation.
- [lfs-folderstore](https://github.com/sinbad/lfs-folderstore) as
  described in the first example use case above, for receiving the new
  `config` on the client-side.
- [desync](https://github.com/folbricht/desync) as described in the
  second example use case above, for receiving the new `config` on the
  client-side `git-lfs-desync`, as well as providing it on the server-side
  `git-lfs-transfer`.
- [Forgejo](https://forgejo.org/) — the `git-lfs-authenticate`
  response extension, `git-lfs-transfer` added for SSH transfer support
  including this new transfer negotiation capability, and HTTP Batch API
  `transfer_config` field

They are available at:

- https://github.com/InSimo/git-lfs/tree/insimo
- https://github.com/InSimo/scutiger/tree/insimo
- https://github.com/InSimo/lfs-folderstore/tree/insimo
- https://github.com/InSimo/desync/tree/insimo
- https://codeberg.org/InSimo/forgejo/src/branch/insimo

They include more changes than necessary for this proposal.
The quality of these implementations is not adequate for submission as-is.
The code changes, tests and documentation were created with the assistance
of AI agents. The design, implementation, and tests were directed and
reviewed by human developers, but only partially for now. They should be
considered **experimental only**. They should not be deployed in production
until the proposed changes are submitted upstream and modified or rewritten
based on received feedback.
