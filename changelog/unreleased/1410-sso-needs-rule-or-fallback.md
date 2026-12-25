# Breaking: a sign-in provider without role rules no longer lets new accounts in

When an SSO (OIDC) provider had no role rules, every account of that provider could sign in and became viewer, with read access to the whole panel. With Google, that could mean any Google account. New accounts are now refused unless a role rule matches or the provider has a fallback role.

- **Nothing changes for people who already have an account:** they keep signing in with the role they have.
- **To keep letting new people in**, add role rules, or set the fallback role: in **Admin settings → Authentication** for the provider that comes from Helm, or `api.oidc.defaultRole: viewer` in the Helm values. For a provider added in the dashboard, add it again with a fallback role, or save the auth settings through the API with its `defaultRole` set. The fallback role goes to every account of the provider that signs in.
- A fallback of "Refuse sign-in" now also works on a provider without rules. Before, it was ignored.

See [SSO group role rules](../../docs/oidc.md#sso-group-role-rules). [PR #1410](https://github.com/GameplanePanel/Gameplane/pull/1410)

Two more security fixes in the same change:

- **Resetting a user's password now also removes their SFTP keys and SFTP password** (from the dashboard or with `bootstrap-admin --force`). Before, a key added by someone who had taken over the account kept working. The user adds their keys again on their profile.
- **The Factorio mod portal user name and token are now sent only to mod download links on `mods.factorio.com`.** Before, someone allowed to install mods on a server could make the agent send them to another `factorio.com` page and read them back. If people you do not fully trust can install mods on a Factorio server, replace the token in its Secret.
