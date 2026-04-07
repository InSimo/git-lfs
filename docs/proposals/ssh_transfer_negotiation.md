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

## Backward compatibility

- Old servers: no `transfers` field / no `transfers=` capability → client
  uses default behavior
- Old clients: ignore unknown `transfers` field / ignore `transfers=`
  capability → continue with SSH or basic protocol
- Agent binary must be installed locally: the server provides config, not
  the binary
