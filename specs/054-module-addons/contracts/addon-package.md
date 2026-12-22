# Contract: addon files in a module

```text
modules/<module>/
├── module.yaml
├── template.yaml
├── locales/<tag>.json                 # also holds the addon's texts
└── addons/<id>/
    ├── addon.yaml
    ├── components/<name>.js           # optional custom components
    └── samples/<source>.json          # preview data, not published
```

Bundle layers are titled with the path (`addons/<id>/addon.yaml`). Limits: `addon.yaml` 256 KiB, component 700 KiB, all addon files of a module 2 MiB, 10 addons.

## `addon.yaml`

Shortened example. Unknown keys are errors.

```yaml
apiVersion: gameplane.local/addon/v1
id: rust-admin
version: 1.0.0
gameplaneMinVersion: 0.8.0
displayName: Rust admin
description: Players, bans, chat, rules and statistics for a Rust server.
icon: shield

game:
  messages: [everyone]            # Minecraft: [everyone, player]
  chatOut: 'say {{.Params.text}}'
  playerId: { source: players, field: id, pattern: '^7656\d{13}$' }

sources:
  - id: players
    kind: command                 # command | program | panel | panel.file
    command: playerlist
    maxAge: 5s                    # at least 2s
    parse:
      json:
        rows: '$'
        fields:
          id:      { path: SteamID, type: playerId }
          name:    { path: DisplayName, type: playerName }
          ping:    { path: Ping, type: number, unit: ms }
          online:  { path: ConnectedSeconds, type: duration }
          health:  { path: Health, type: number }
          address: { path: Address, type: ip }
  - id: playerHistory
    kind: program
    query: players.get            # ready-made program: see gate-api.md
    params: { id: playerId }

events:
  - id: chat
    from: { type: Chat }          # pushed by RCON; or: from: { log: '<regex>' }
    parse: { json: { fields: { playerId: UserId, name: Username, text: Message, channel: Channel } } }
    as: chat                      # chat | join | leave | death | custom

actions:
  - id: ban
    as: ban                       # what it corresponds to today; missing means console
    run: command                  # command | program
    command: 'banid {{.Params.id}} "{{.Params.name}}" "{{.Params.reason}}"{{if .Params.duration}} {{.Params.duration}}{{end}}'
    endsByItself: true            # the game lifts a timed ban
    danger: true
    params:
      - { name: id, type: playerId, required: true }
      - { name: name, type: playerName, required: true }
      - { name: reason, type: string, maxLength: 200 }
      - { name: duration, type: duration, units: [m, h, d] }

history:
  chat: { event: chat }
  sessions: { join: join, leave: leave }
  samples: { source: server, every: 30s, fields: [players, fps, memory, entities] }

outbound:
  - id: discord
    domain: discord.com
    purpose: Send alerts to your Discord channel
    methods: [POST]
    pathPrefix: /api/webhooks/
    secret: { setting: discordWebhook, in: url }   # url | header:<name> | query:<name>

settings:                         # same field types as configSchema today
  - { name: discordWebhook, type: secret, displayName: Discord webhook }

program: { type: ready-made }     # or: { type: custom, image: 'repo@sha256:…', memory: 96Mi }
database: { size: 1Gi }

components:
  - { name: live-map, height: 480, sources: [positions, mapImage], actions: [teleport] }

screens:
  - id: players
    title: Players
    icon: users
    layout:
      - component: playerList
        source: players
        rowScreen: player
        actions: [kick, ban]
```

## Rules checked by `addonpkg`

1. Every ID is unique and every reference resolves.
2. A `playerId` parameter must match `game.playerId.pattern` before the command is rendered. All other parameters pass today's injection guard.
3. A command is one line of at most 1,000 characters. The game's password is kept out of answers by the agent (see [agent-game-link.md](agent-game-link.md)).
4. An `ip` field cannot appear in an alert or, without `sendsIp: true` on the service, in an outside call.
5. A `message` effect to one player needs `player` in `game.messages`.
6. `run: program`, `history`, rules and schedules need a `program`; `history` needs a `database`.
7. `outbound.domain` is one exact host name: no wildcard, port or address.

## `gp-module`

| Command | Effect |
|---|---|
| `gp-module init --addon <id>` | A working addon: one table, one button, one chart, samples |
| `gp-module validate` | All rules above, offline, each with file and line. Warns when a custom component is used, with the question whether a shared one fits (FR-017) |
| `gp-module preview --addon <id>` | Serves the real renderer on localhost with the samples: light, dark, mobile width |
| `gp-module package` | Adds the layers; checks the total size against older versions' limit |

The JSON schema `.schema/addon.schema.json` is generated in Gameplane (`make module-schema`), like the template's.
