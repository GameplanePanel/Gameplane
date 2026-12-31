# Personal MCP tokens

A personal MCP token lets an AI assistant read your Gameplane panel through the
Model Context Protocol (MCP). You create it in the dashboard and give it to the
Gameplane MCP server, which runs on your own computer.

A token is read-only. It never sees more than you can see yourself.

You do not need `kubectl`, Kubernetes access or the [add-on](addons.md)
`gameplane-mcp-server` for this. That add-on is the separate cluster debugging
mode, which is described in [mcp-server](security.md#mcp-server-optional).

## Create a token

Any signed-in user can do this.

1. Open **User settings → MCP tokens** (in the avatar menu, top right).
2. Select **Create token**.
3. Enter a name, for example `claude-desktop`.
4. Under **Expires in**, choose 7, 30, 90 or 365 days. The default is 30.
5. Select **Create**, then copy the token.

The token starts with `gpmcp_` and is shown only once. The panel stores only a
hash of it. If you lose the token, revoke it and create another.

## Connect an assistant

The **Token created** dialog also shows a ready-made **MCP client
configuration**. Copy it into your assistant's MCP settings. It looks like this:

```json
{
  "mcpServers": {
    "gameplane": {
      "command": "docker",
      "args": [
        "run", "--rm", "-i",
        "-e", "GAMEPLANE_PANEL_URL",
        "-e", "GAMEPLANE_MCP_TOKEN",
        "ghcr.io/gameplanepanel/gameplane/mcp-server:edge", "serve"
      ],
      "env": {
        "GAMEPLANE_PANEL_URL": "https://panel.example.com",
        "GAMEPLANE_MCP_TOKEN": "gpmcp_..."
      }
    }
  }
}
```

Then ask the assistant to run the `whoami` tool. It should answer with your
username.

- The panel address must use `https://`. Plain `http://` works only for
  `localhost`.
- For a private certificate authority, set `GAMEPLANE_PANEL_CA` to its
  certificate file. With Docker, also pass `-e GAMEPLANE_PANEL_CA` and mount the
  file into the container.
- Pass the token only through `GAMEPLANE_MCP_TOKEN`. There is no command-line
  flag for it, so it does not end up in your shell history.

The [MCP server README](https://github.com/GameplanePanel/mcp/blob/master/README.md)
lists the tools and other ways to run it.

## What a token can read

| Can read, if you can | Can never do |
| --- | --- |
| Servers, their events, pods, status, players and mods | Change anything |
| Logs, including older lines | Send console commands |
| Backups, schedules, restores and backup destinations (no passwords) | Read or download server files, backups or capture files |
| Templates, modules, clusters, namespaces, DNS zones and the list of captures | Read credentials |
| Users, roles and the audit log | Create, list or revoke tokens |

Each request checks your current cluster, namespace and server access.
A Block also applies to a token. On a server with live logs alone, the token
cannot replay earlier lines. MCP uses the history permission and cannot open
a live socket. It cannot read pack status or export logs or audit records.

The assistant receives what it reads, including permitted log lines and
player names, so use one you trust with that data.

## Revoke a token

In **User settings → MCP tokens**, select **Revoke** on the token. Any client that
uses it stops working at once. The **Last used** column helps you find tokens
you no longer need.

A token also stops working when:

- it expires,
- your password is changed or reset,
- your account is deleted.

Expired and revoked tokens stay in the list for 30 days.

## What an administrator sees

On the **Users** page, open the menu for a user and select **MCP tokens**.
The dialog shows token names, expiry and last use. It never shows a stored
token value. The account holder can still manage personal tokens in Settings.

| To | Permission |
| --- | --- |
| See another user's token metadata | `userTokens:read` or `users:read` |
| Revoke a token | The same view and either `userTokens:revoke` or `users:manage` |

The panel checks whether you can change credentials for the chosen account.
A token revocation grant alone cannot change a protected administrator.

The audit log records token use under the name `<user> (mcp)`. `mcp-session`
marks a new client session, and `mcp-refused` a request that was refused.

## Limits

| Limit | Value |
| --- | --- |
| Active tokens per user | 10 |
| Name | 1 to 64 characters, unique among your active tokens |
| Requests per token | 5 per second, with bursts of 50 |
| Failed tokens per IP address | 5 per minute, with bursts of 10 |

## Troubleshooting

| What you see | What to do |
| --- | --- |
| "you already have 10 active tokens; revoke one before creating another" | Revoke a token you no longer use. |
| "a token with this name already exists" | Choose another name. |
| 401 from the panel | The token expired or was revoked, or your password changed. Create a new one. |
| 403 from the panel | You may not see this data yourself, or tokens cannot reach it. |
| 429 from the panel | Too many requests. Wait a moment. |
