# SSH transfer negotiation proposal

## Problem

Custom transfer agents (like desync) must be manually configured on every
client with `lfs.standalonetransferagent` and `lfs.customtransfer.<name>.*`
settings. There is no way for the server to advertise which custom transfers
it supports, or to provide the runtime configuration the agent needs (store
URLs, chunk sizes, etc.).

The HTTP Batch API already supports transfer negotiation (client sends a
`transfers` list, server picks one), but this does not help SSH-only
deployments or agents that bypass the Batch API entirely.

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

Custom transfers carry a `config` field with agent-specific configuration.
The `config` is opaque to git-lfs and forwarded unchanged to the agent's
init message.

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
2. **Path A** (git-lfs-transfer available, `sshtransfer=negotiate`): check
   `transfers=` capability. If a custom agent matches, call `authenticate`,
   cache the result, shut down SSH, use the agent.
3. **Path B** (no git-lfs-transfer): check `transfers` from
   `git-lfs-authenticate` response. If a custom agent matches, use it.

### `sshtransfer` mode interaction

- `negotiate` (default): full auto-discovery via both paths
- `always`: no auto-discovery — user explicitly chose SSH protocol
- `never`: auto-discovery via `git-lfs-authenticate` only (Path B)

## Server implementation

### `git-lfs-authenticate`

The server's SSH auth command includes `transfers` in its JSON response
based on storage configuration. For example, a Forgejo instance with desync
storage enabled would return `["desync", "basic"]`.

### `git-lfs-transfer`

The server advertises `transfers=` in its capability list and handles the
`authenticate` command in its command loop.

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
has significant drawbacks:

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

## Example use case: LFS on a shared NAS

A team uses an internal SSH git server where LFS files are stored on a
NAS mounted at `/mnt/nas/lfs/`. The server runs scutiger's
`git-lfs-transfer`, which reads and writes LFS objects directly on the
NAS. Clients without any custom agent use the standard SSH protocol —
all LFS traffic is relayed through the SSH server.

When clients install `lfs-folderstore` and the server advertises it as
a preferred transfer (via `.lfs-authenticate.json` or the
`git-lfs-transfer` `transfers=` capability), the auto-negotiation kicks
in. The server provides the NAS path in the config, and lfs-folderstore
accesses the files directly — bypassing the SSH relay entirely.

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

## Backward compatibility

- Old servers: no `transfers` field / no `transfers=` capability → client
  uses default behavior
- Old clients: ignore unknown `transfers` field / ignore `transfers=`
  capability → continue with SSH or basic protocol
- Agent binary must be installed locally: the server provides config, not
  the binary
