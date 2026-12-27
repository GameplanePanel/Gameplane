# Contract: automatic checks

## Suite (`web/e2e/guides/`)

Reads the guide files and needs no code per guide. Settings: `GUIDES_HOST`, and `GUIDES_VIA=demo` (open the demo directly) or `docs` (start from the docs page).

| Run | How | Proves |
|---|---|---|
| Mouse | performs each action step's `show` with real mouse and keyboard input at 1440 × 900 | each action can be done and is recognised |
| Show me | presses **Show me** on each action step | FR-011 |
| Keyboard | the same without mouse, using F6 | SC-007 |
| Phone | 390 × 844, touch | control and card both visible, the card not over the control |
| Back | with the `other` entries instead of the sample ones, from the last step back to the middle, then to the end | replay keeps the reader's choices |

Steps that only explain are passed with **Continue** in every run.

At every step of each run: the target exists exactly once, and each bold name in the text matches one of the step's controls ([rule 4](guide-definition.md#rules)). At every action step: it was **not** already done when it appeared. The player accepts a result that already holds, because a reader may be ahead (R4). This suite follows the steps in order, so there it means that the reader would never see the step, which is a mistake in the guide. During a whole run: no request to another origin, no browser error, nothing in the real storage.

A failure reads `create-server › name: not recognised as done after its actions`.

## Unit tests

Player: conditions, placement, off-track, replay order, the top-layer mark (R3), messages. Mock: state tables, event stream, upload. Guide files: word limit, notices with links, unique names.

## Gameplane CI

A job **web guides** builds the demo and runs the suite with `GUIDES_VIA=demo`. It runs when `web` is affected, like **web e2e (mock)**, and is part of `ci gate`. One worker per guide keeps it under ten minutes.

## Website CI and publishing

1. Build the site, then the demo from the pin (as today).
2. `scripts/check-guides.sh`: `src/data/guides.json` equals the built one; each guide has one block, on its `docsPage`.
3. Serve `dist/` and run the pinned commit's suite with `GUIDES_VIA=docs`, all five runs.
4. On every docs page with a guide: before the start, no request under `/demo/`.

`deploy.yaml` runs steps 1 to 4 before the upload, so a failed guide leaves the old site online (FR-028).
