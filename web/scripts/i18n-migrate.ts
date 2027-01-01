#!/usr/bin/env node
// i18n codemod (spec 019 T052). Wraps hard-coded UI strings in
// `intl.formatMessage(...)` calls with generated `web.<path>.<slug>` ids, adds a
// `useOptionalIntl()` hook to the owning component and a description stub.
//
//   node scripts/i18n-migrate.ts [--dry-run] [--join-spaces] [--report <file>] [--root <dir>] <file|dir|glob>...
//   node scripts/i18n-migrate.ts --check [--root <dir>] <file|dir|glob>...
//
// --join-spaces (also run on every migrated file) replaces JSX `{" "}` children by a plain
// space on the same line. --check is read-only: it reproduces the formatjs lint rules
// (no-literal-string-in-jsx, enforce-placeholders, enforce-description, id regex) and exits
// 1 when it finds anything.
//
// Run from web/. --root is the directory whose `src/` child defines id paths
// (default: the current directory). Erasable TypeScript only (Node 22 type
// stripping). Parse TS/TSX directly; edits use the original JavaScript string offsets.
import fs from "node:fs";
import path from "node:path";
import { type Edit, snippet } from "./i18n-migrate-ast.ts";
import { type FileReport, type MigrateResult, migrateFile } from "./i18n-migrate-transform.ts";
import { type Finding, checkFile } from "./i18n-migrate-check.ts";

function walk(dir: string): string[] {
  const out: string[] = [];
  for (const ent of fs.readdirSync(dir, { withFileTypes: true })) {
    const p = path.join(dir, ent.name);
    if (ent.isDirectory()) out.push(...walk(p));
    else if (/\.tsx?$/.test(ent.name)) out.push(p);
  }
  return out;
}

function collectInputs(input: string): string[] {
  if (/[*?[\]{}]/.test(input)) {
    return fs.globSync(input, { cwd: process.cwd() }).map((p) => path.resolve(process.cwd(), p));
  }
  const abs = path.resolve(input);
  if (fs.existsSync(abs) && fs.statSync(abs).isDirectory()) return walk(abs);
  return [abs];
}

function previewDiff(displayPath: string, original: string, edits: Edit[]): void {
  console.log(`--- a/${displayPath}`);
  console.log(`+++ b/${displayPath}`);
  for (const e of [...edits].sort((a, b) => a.start - b.start)) {
    const line = original.slice(0, e.start).split(/\r\n|[\r\n\u2028\u2029]/).length;
    console.log(`@@ ${displayPath}:${line} @@`);
    const oldLines = original.slice(e.start, e.end).split("\n").slice(0, 6);
    const newLines = e.text.split("\n").slice(0, 6);
    for (const l of oldLines) console.log(`-${l}`);
    for (const l of newLines) console.log(`+${l}`);
  }
}

function main(): void {
  const args = process.argv.slice(2);
  let dryRun = false;
  let check = false;
  let joinOnly = false;
  let reportPath: string | undefined;
  let root = process.cwd();
  const inputs: string[] = [];
  for (let i = 0; i < args.length; i++) {
    const a = args[i];
    if (a === "--dry-run") dryRun = true;
    else if (a === "--check") check = true;
    else if (a === "--join-spaces") joinOnly = true;
    else if (a === "--report") reportPath = args[++i];
    else if (a === "--root") root = path.resolve(args[++i]);
    else inputs.push(a);
  }
  if (inputs.length === 0) {
    console.error("usage: node scripts/i18n-migrate.ts [--dry-run] [--join-spaces] [--report <file>] [--root <dir>] <file|dir|glob>...\n       node scripts/i18n-migrate.ts --check [--root <dir>] <file|dir|glob>...");
    process.exitCode = 2;
    return;
  }

  const files = [...new Set(inputs.flatMap(collectInputs))].sort();
  const srcDir = path.join(root, "src");
  const reports: FileReport[] = [];
  const kindTotals: Record<string, number> = {};
  let migratedTotal = 0;
  let changedFiles = 0;
  const findings: Finding[] = [];

  for (const file of files) {
    const rel = path.relative(srcDir, file).split(path.sep).join("/");
    if (rel.startsWith("..") || path.isAbsolute(rel)) {
      console.error(`skip (outside ${srcDir}): ${file}`);
      continue;
    }
    if (/\.test\.tsx?$/.test(file) || /\.d\.ts$/.test(file)) continue;
    if (check) {
      findings.push(...checkFile(file, root));
      continue;
    }
    if (rel.startsWith("generated/") || rel.startsWith("lib/i18n/")) continue;

    let result: MigrateResult;
    try {
      result = migrateFile(file, root, !joinOnly);
    } catch (err) {
      // Nothing is written for a file whose migration failed.
      const message = snippet(err instanceof Error ? err.message : String(err));
      reports.push({
        path: path.relative(root, file).split(path.sep).join("/"),
        migrated: 0,
        skipped: [{ line: 0, kind: "icu-error", text: message }],
      });
      kindTotals["icu-error"] = (kindTotals["icu-error"] ?? 0) + 1;
      console.error(`icu-error: ${file}: ${message}`);
      continue;
    }
    reports.push(result.report);
    migratedTotal += result.report.migrated;
    for (const s of result.report.skipped) kindTotals[s.kind] = (kindTotals[s.kind] ?? 0) + 1;
    if (result.output === result.source) continue;
    changedFiles += 1;
    if (dryRun) {
      previewDiff(result.report.path, result.input, result.edits);
    } else {
      fs.writeFileSync(file, result.output);
    }
  }

  if (check) {
    findings.sort((a, b) => a.file.localeCompare(b.file) || a.line - b.line || a.col - b.col);
    for (const f of findings) console.log(`${f.file}:${f.line}:${f.col} ${f.rule} ${f.message}`);
    process.exitCode = findings.length > 0 ? 1 : 0;
    return;
  }
  if (reportPath) {
    const totals = { files: reports.length, changedFiles, migrated: migratedTotal, skipped: kindTotals };
    fs.writeFileSync(reportPath, `${JSON.stringify({ files: reports, totals }, null, 2)}\n`);
  }
  const mode = dryRun ? "would migrate" : "migrated";
  console.log(`i18n-migrate: ${mode} ${migratedTotal} site(s) in ${changedFiles} file(s); skipped ${JSON.stringify(kindTotals)}`);
}

main();
