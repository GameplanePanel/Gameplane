# Contract: docs page and frame

## Address

`/demo/?guide=<id>` opens a guide at its first step. `&step=<n>` is internal, for going back; the player removes it from the address at once, so that a reload starts at the first step. An unknown guide gives `cannot-run` with reason `unknown-guide`. Without `guide`, the demo behaves as today.

On the docs page, `?guide=<id>` starts the guide of that page. An id that belongs to another page redirects there.

## Messages, frame to page

Sent with `postMessage` to the website's own origin. The page accepts only messages from its own frame and origin; everything else is ignored.

| `type` | Further fields | When |
|---|---|---|
| `gameplane-guide:ready` | `guide`, `version`, `steps` | The first step is usable |
| `gameplane-guide:step` | `index`, `total` | A step is shown |
| `gameplane-guide:finished` | | The end card is shown |
| `gameplane-guide:leave` | | The reader chose **Leave guide** or closed the end card |
| `gameplane-guide:open` | `href` | A link of the end card; the page checks that it is on the website |
| `gameplane-guide:cannot-run` | `reason`: `unknown-guide`, `worker-refused`, `error` | The guide could not start |

There are no messages from page to frame. The page may resize or remove the frame at any time.

## The page's side

- Before the start: a real `<button>`, no `<iframe>` element and no preload. Without JavaScript the button is hidden and a sentence says that the guide needs it.
- The frame has a `title` with the guide's name. Focus moves into it at `ready`, and back to the button on leaving.
- No `ready` within 20 seconds counts as `cannot-run`.
- Enlarged: the frame covers the window by CSS, not by the browser's full-screen mode, which iPhones do not offer for frames. The page behind does not scroll. The switch to shrink stays outside the frame.
- Switching between enlarged and normal must not reload the frame, so the element is never moved in the page.

## Inside the frame

- Links that lead out of the demo open in a new tab. Addresses the mock cannot serve (single sign-on, downloads) show a notice "This needs a real install" instead of leaving the guide.
- **F6** moves focus between the step card and the control.
- The card is a named region. A new step is announced politely, once.
- With reduced motion set, the ring does not pulse and scrolling is immediate.
- Light or dark follows the reader's system, as in the demo.
