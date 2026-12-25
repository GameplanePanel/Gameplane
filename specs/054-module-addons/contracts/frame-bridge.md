# Contract: custom component frame

## The frame

`<iframe sandbox="allow-scripts" allow="" referrerpolicy="no-referrer">` with the address `/servers/{name}/addons/{id}/components/{component}/frame`. The answer is one page: bootstrap script, then component script, both inline with a hash. Headers:

```text
Content-Security-Policy: sandbox allow-scripts; default-src 'none'; script-src 'sha256-…' 'sha256-…';
  style-src 'unsafe-inline'; img-src data: blob:; font-src data:; frame-ancestors 'self';
  form-action 'none'; base-uri 'none'; require-trusted-types-for 'script'; trusted-types 'none'
Cross-Origin-Embedder-Policy: require-corp
Cross-Origin-Resource-Policy: same-origin
X-DNS-Prefetch-Control: off
Permissions-Policy: camera=(), microphone=(), geolocation=(), clipboard-read=(), clipboard-write=()
Cache-Control: private, max-age=31536000, immutable      # the address carries the content hash
```

The API's general `X-Frame-Options: DENY` and `frame-ancestors 'none'` are replaced for this route only. The answer contains no user data, and the session cookie is not readable from the frame's opaque origin.

The bootstrap deletes `RTCPeerConnection` and its variants before the component runs. The dashboard checks for Trusted Types first and shows "Your browser cannot show this component safely" without it.

## Messages

After the frame says `ready`, the dashboard checks `event.source` and sends one message with a `MessagePort`. Everything else uses that port. The port closes when the frame loads anything else.

| Direction | Type | Content |
|---|---|---|
| in | `init` | component name, declared sources and actions the user may use, tokens (colors, fonts, radii), language, texts, light or dark |
| in | `theme`, `language` | on change |
| in | `data` | `{source, rows, readAt, state}` |
| in | `result` | `{requestId, result}` |
| out | `subscribe`, `unsubscribe` | `{source, params}`; undeclared: `error: not_declared` |
| out | `action` | `{action, params, requestId}`; undeclared or without the right: refused. The panel shows a confirmation with the action's name and values before sending |
| out | `height` | 80 to 2,000 pixels |
| out | `error` | shown in the component's place |

Limits: 64 KiB per message out, 20 messages a second, one open confirmation at a time. No `ready` within 10 seconds, or no answer to a ping for 5 seconds, replaces the frame by the error state with "Try again".

## For the author

The bootstrap offers `gp.data(source, params, callback)`, `gp.action(id, params)`, `gp.text(id)`, `gp.theme`, and `gp.ui` (button, input, badge, table, tooltip in the panel's style). Trusted Types blocks `innerHTML`; `gp.el()` builds elements from plain values.
