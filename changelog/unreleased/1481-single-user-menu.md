# One user menu in the dashboard

Your name, role, the Light, Dark and System choices and **Sign out** are now
only in the avatar menu at the top right, on desktop and mobile. The copy at the
bottom of the sidebar is gone. **Theme & Appearance** in that menu is now called
**All theme settings**. The sidebar header now lines up with the top bar, and
the "…" menu buttons have centred dots. If you use a custom CSS overlay that
targets `[aria-label="Sidebar footer"]`, remove those rules: they no longer
match anything. [PR #1481](https://github.com/GameplanePanel/Gameplane/pull/1481)
