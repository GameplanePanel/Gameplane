# Contract: guide definition

Files: `web/src/demo/guides/content/<id>.ts`, each exporting one `Guide`. The types are the contract between guide authors and the player.

```ts
interface Guide {
  id: string;
  title: string;
  goal: string;
  minutes: number;
  docsPage: string;                 // slug of the docs page
  start: string;                    // "/servers/new"
  sample: SampleName;
  steps: Step[];
  end: { summary: string[]; docsSection: string; next: { guide: string } | { docsPage: string } };
}

type Step = ExplainStep | ActStep;

interface StepBase {
  id: string;
  text: string;                     // plain text, `code` allowed, at most 60 words
  target: Anchor;                   // value of a data-guide attribute
  mentions?: Anchor[];              // other controls named in the text, not used in `show`
  notice?: "overwrites" | "made-up-secret" | "outside";
  link?: { label: string; href: string };   // docs page or https address, opens in a new tab
}
interface ExplainStep extends StepBase { kind: "explain" }
interface ActStep extends StepBase {
  kind: "act";
  done: Result;
  show: Action[];
  usually?: string;                 // "2 to 5 minutes"
}

type Result =
  | { visible: Anchor }
  | { path: string }                // address pattern, "/servers/:name"
  | { chosen: Anchor; value: string }   // select, radio or checkbox; never a text field
  | { practice: (state: PracticeState) => boolean };

type Action =
  | { press: Anchor }
  | { type: Anchor; text: string }
  | { choose: Anchor; option: string }
  | { file: Anchor; sample: SampleFile }
  | { wait: Result };
```

## Rules

1. `Anchor` is a union of all names in use, so a misspelt name does not compile. Names are `<screen>.<control>`.
2. An anchor marks one control on the screen. In a list, the row carries the anchor with its name: `servers.row:lobby`.
3. After `show`, `done` must hold. The checks prove it for every step.
4. `text` names buttons exactly as the English dashboard does. Each name in **bold** must be the accessible name of the step's `target`, of a control used in `show`, or of one in `mentions`. The checks compare them.
5. An explaining step points at the part of the screen it explains, for example a whole section.
6. No real host names, addresses or people: use `example.com`, `192.0.2.0/24` and the sample users.
7. A guide does not repeat facts that are missing in its docs page (FR-017). Reviewers check this.

## Example

```ts
{
  id: "name",
  kind: "act",
  target: "create-server.name",
  text: "Give the server a name, for example `lobby`, then press **Continue**. The name becomes part of its address inside the cluster and cannot be changed later.",
  done: { visible: "create-server.network" },
  show: [{ type: "create-server.name", text: "lobby" }, { press: "create-server.continue" }],
}
```
