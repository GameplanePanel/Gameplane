# Role and access changes no longer sign the user out

Changing a user's role, or adding or removing one of their role assignments,
no longer ends that user's dashboard and SFTP sessions. The new permissions
apply on their next request, and open consoles, log streams and transfers that
the new permissions no longer allow close within a few seconds. Password
resets, disabled accounts and sign-off still end sessions as before. [PR #1247](https://github.com/GameplanePanel/Gameplane/pull/1247)
