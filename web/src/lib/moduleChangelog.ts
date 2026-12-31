/**
 * Builds the changelog.yaml of a new module from one note, for the version
 * that its module.yaml names. Without a note or a version there is no file.
 */
export function firstChangelog(moduleYaml: string, note: string, important: boolean): string | undefined {
  const version = /^version:[ \t]*["']?([^\s"'#]+)/m.exec(moduleYaml)?.[1];
  if (!version || !note.trim()) return undefined;
  // A JSON string is a valid double-quoted YAML string.
  return [
    "apiVersion: gameplane.local/module-changelog/v1",
    "releases:",
    `  - version: ${JSON.stringify(version)}`,
    ...(important ? ["    important: true"] : []),
    `    notes: ${JSON.stringify(note.trim())}`,
    "",
  ].join("\n");
}
