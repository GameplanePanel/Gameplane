# Research: Interactive guides on the docs website

Facts were checked on 2026-12-26: Gameplane `e81fbf47f`, website `b2f2416`, spec 039 branch as of that day. "Tried" means run in a browser against a real demo build.

## R1: The demo in an iframe

**Decision**: show `/demo/` in an iframe from the same website.

**Rationale**: tried. The docs page and the demo share one origin, so the demo's service worker starts inside the frame as it does in a tab.

| Measured | Result |
|---|---|
| Data until the create-server wizard shows | 0.9 MB compressed |
| Time, no limit / 20 Mbit/s with 40 ms delay | 0.9 s / 1.3 s |
| Requests to other hosts | 0 |
| Layout in a 1096-pixel frame | desktop |
| Service worker refused | **empty page**, error only in the console |

The empty page must be fixed: `main.tsx` does not handle a failed start today. The production dashboard forbids being framed (`frame-ancestors 'none'`). That stays; GitHub Pages sends no such header for the demo.

**Alternatives**: opening the demo in a new tab (loses the page the reader came from); redrawn screens (rejected in OD-1).

## R2: Where guides live

**Decision**: guides and player in Gameplane's `web/src/demo/`, run inside the frame.

**Rationale**: steps depend on dashboard controls. In the same repository, a change to a control and to the guide is one pull request, and CI there fails before the website is concerned. The website could reach into the frame, since the origin is the same. Its steps would then break only when the pin moves, long after the change.

**Consequence**: correcting a step text needs a Gameplane pull request and a new pin.

**Alternatives**: all in the website (above); a tour library such as Shepherd or driver.js. Those bring placement and highlighting, but not recognising results, replay or working above React Aria dialogs, which is most of the work here.

## R3: An overlay above dialogs

**Decision**: the card is rendered outside the app's root, with `data-react-aria-top-layer="true"` and a z-index above 100000.

**Rationale**: most guide steps happen in dialogs. React Aria makes everything outside an open dialog `inert`, keeps focus inside it, and closes some popovers on an outside click. Its code skips elements with this attribute in all three cases; its own toasts use it. Tried with the "Invite user" dialog open:

| Card | Result |
|---|---|
| Without the attribute | `inert`, cannot be clicked |
| With it, z-index 99999 | under the dialog's backdrop (100000), cannot be clicked |
| With it, higher z-index | clickable, takes focus, the dialog stays open |

The attribute is not a documented interface, so a unit test guards it on each dependency update.

**Keyboard**: Tab stays inside an open dialog, so **F6** moves between the card and the control. React Aria uses the same key to move between page regions. The card names it.

## R4: Knowing that a step is done

**Decision**: a step declares a result, checked whenever the page, the address or the practice state changes.

**Rationale**: watching for clicks would count refused actions and miss actions done another way. Results: a control is visible, an address is open, an exact choice is selected, or the practice state has a property (for example "a restore of this server succeeded").

**Rule**: free text is never a result in itself, because "m" is already a valid server name and the step would jump ahead while the reader types. Such steps are "Type a name, then press Continue", done when the next page of the wizard shows.

**Alternatives**: a **Next** button on every step (the reader could skip without doing anything; excluded by FR-009).

## R5: Going back

**Decision**: reload the demo and perform the earlier steps automatically, behind a short "Preparing this step" cover, with waiting times set to zero.

**Rationale**: the demo holds its data in memory, the screens hold theirs in React state, and dialogs hold half-filled forms. Saving and restoring all of it is not realistic. Repeating the steps always gives the right state, and uses the actions that **Show me** needs anyway. The same mechanism repairs a guide whose sample server the reader deleted.

**The reader's own choices**: the player notes what the reader typed or chose in the controls that the steps name, and replay uses that instead of the sample value. A server the reader called `castle` is still `castle` after going back. Files are the exception: replay uses the sample file. The notes pass through the reload in the frame's `window.name`, are read and cleared at once, and disappear with the frame. **Start over** drops them.

**Limit**: what the reader did outside the guide's steps is not repeated.

## R6: Naming controls

**Decision**: a `data-guide="create-server.continue"` attribute on the controls the guides use.

**Rationale**: button texts are translated and change; CSS classes and structure change more. The attribute shows whoever edits a component that a guide uses it. It costs a few bytes in production and has no effect there. The existing `data-testid` attributes belong to tests, and a test may be changed without thinking of the website.

## R7: Nothing kept, nothing sent

**Decision**: in guide mode, `localStorage` and `sessionStorage` are replaced by in-memory versions before the app starts.

**Rationale**: the dashboard stores language and theme there, and the website, the demo and all tabs share one store. Without this, a guide could change what the free demo or another guide shows, and something would stay after closing. Tried: the dashboard runs normally and the real stores stay empty. No request leaves, because the mock's last rule refuses everything unknown.

**Files**: "Bring an existing world" needs an archive. The step offers a made-up sample file, so nobody has to pick one of their own. If they do, it is not read.

## R8: Waiting times

**Decision**: one clock for all simulated states, with three speeds: normal (seconds), zero (replay), and driven by the tests.

**Rationale**: today a new server is "Running" at once. The real states are part of what people should learn. Screens refresh by polling every 3 to 10 seconds, so a state lasts at least one polling interval of its screen; otherwise it would be skipped unseen. The step says how long the real thing usually takes.

**Existing tests**: `handlers.test.ts` expects immediate results. The timed states are therefore an option that `start.ts` turns on, and those tests stay unchanged.

## R9: Titles and minutes on the website

**Decision**: the demo build writes `guides.json`; the website commits a copy, and CI compares the two.

**Rationale**: the website is built before the demo, because its build empties the output folder, and `npm run dev` should work without building the dashboard. A committed copy keeps both true.

## R10: Same suite, two hosts

**Decision**: the Playwright suite lives in Gameplane and takes the address of the host as a setting.

**Rationale**: `build-demo.sh` already checks out the pinned commit, so the website runs the suite that belongs to exactly the guides it publishes. Two suites would drift apart.
