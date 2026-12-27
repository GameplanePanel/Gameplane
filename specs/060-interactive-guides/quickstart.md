# Quickstart: check the guides by hand

What the automatic checks cannot judge: whether guides teach, and whether they match the real product. Contracts: [guide definition](contracts/guide-definition.md), [frame](contracts/frame-protocol.md), [checks](contracts/checks.md).

## Before you start

- The website with its demo: `npm ci && npm run build && scripts/build-demo.sh && npx astro preview` in `website/`.
- For part 3: a disposable cluster with the same Gameplane version (`make dev-up`). Never a production install.

## 1. A reader's first guide (US1, US3)

1. Open `/docs/create-a-server/` with the browser's network list open.
   **Expected**: guide block with title, minutes and version; nothing under `/demo/` loaded.
2. Press **Start guide**. **Expected**: the wizard's start in the page, first step within 5 seconds.
3. Type `Bad_Name` where the name is asked. **Expected**: the dashboard's own message; the step stays.
4. Open another screen from the menu. **Expected**: the card says so; one click brings you back.
5. Use **Show me**, then **Back** twice. **Expected**: the right screen each time.
6. **Enlarge**, then **Shrink**. **Expected**: same step.
7. Finish. **Expected**: summary, a docs link and one next guide. **Leave** puts you back on the page where you were.

## 2. Awkward conditions (US1, US3)

| Do | Expected |
|---|---|
| Block service workers for the site | A sentence why, and a pointer to the text; no empty frame |
| Turn JavaScript off | Complete page, a sentence that the guide needs it |
| Open two guides and the free demo in three tabs | No effect on each other |
| Set the browser to French | Guide and dashboard in English |
| Use a real phone | Step and control visible together |
| Use a screen reader and only the keyboard | Each step is read once; F6 reaches the control |

## 3. Against the real product (US2, FR-006)

For each guide, do the task on the cluster with the guide open beside it. Compare order, names, choices, warnings and states.
**Expected**: the only differences are waiting times and sample names. Repeat for the guides whose screens changed in a release.

## 4. A broken guide cannot be published (US5)

On a throwaway branch in Gameplane, remove `data-guide` from the wizard's **Continue** button.
**Expected**: **web guides** fails and names `create-server` and the step. Pin that commit on a website branch: its CI fails the same way.

## 5. With people (SC-001, SC-002)

Give "Create a server" to five people who have never used Gameplane, without help.
**Expected**: at least four finish in under 5 minutes, and at least four then create a server on a real test install without opening the docs again.
