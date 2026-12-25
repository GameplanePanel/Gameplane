# minecraft-bedrock — E2E Probe Specification

## Coverage Status

- **Status**: covered-in-ci
- **Depth**: JOINED
- **Test**: TestGameServer_MinecraftBedrockBot_Joined
- **Bucket**: bot-fast
- **Last Verified**: 2026-12-23
- **Blocker**: —
- **Blocker Class**: —

## Purpose

Joins the server as a real Bedrock client with [gophertunnel](https://github.com/Sandertv/gophertunnel)
and waits for the player to spawn. The server runs with Xbox sign-in off, because CI has no Xbox account.

The client speaks one protocol version. When Mojang's server version in `minecraft_bedrock_bot_e2e_test.go`
moves, move gophertunnel in `test/e2e/go.mod` with it.
