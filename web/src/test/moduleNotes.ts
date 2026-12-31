import type { ModuleUpdate, ServerModuleNotes } from "@/types";

/** A note with everything that a note can hold. */
export const importantNote = `The world is stored in another folder from this version on. Copy it **before** you update.

1. Stop all players from joining.
2. Run this command while the server is running:

   \`\`\`sh
   kubectl -n gameplane-games exec my-server-0 -- cp -r /old /data/world
   \`\`\`

Read the [full guide](https://github.com/GameplanePanel/module).`;

export function makeModuleUpdate(over: Partial<ModuleUpdate> = {}): ModuleUpdate {
  return {
    module: "valheim",
    source: "default",
    installedVersion: "1.0.0",
    targetVersion: "2.0.0",
    follows: false,
    held: false,
    changelogState: "Available",
    requiresConfirmation: true,
    notesFingerprint: "sha256:first",
    releases: [
      { version: "2.0.0", date: "2026-12-25", important: true, notes: importantNote },
      { version: "1.1.0", date: "2026-12-18", important: false, notes: "The server list shows the real player count." },
      { version: "1.0.2", notes: "New image with security fixes." },
      { version: "1.0.1", notes: "First small fix." },
    ],
    missingVersions: [],
    servers: {
      items: [
        { namespace: "gameplane-games", name: "my-server", effect: "restarts" },
        { namespace: "gameplane-games", name: "weekend", effect: "next-start" },
        { namespace: "gameplane-games", name: "roleplay", effect: "waits" },
      ],
      hidden: 1,
    },
    ...over,
  };
}

export function makeServerModuleNotes(over: Partial<ServerModuleNotes> = {}): ServerModuleNotes {
  return {
    module: "valheim", runsVersion: "1.0.0", installedVersion: "1.0.0", offeredVersion: "1.0.0",
    done: [], ahead: [], notesUnreadable: false, ...over,
  };
}
