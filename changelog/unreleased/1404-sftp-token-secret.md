# SFTP works with Argo CD, and one client can no longer exhaust its memory

`sftp.serviceTokenSecret` now also works for the SFTP endpoint in the panel's
own cluster, where it was ignored. With Argo CD or `helm template` the chart
made a new service token and host key on every render, which broke SFTP logins.
Create both Secrets once and name them, as shown in
[Argo CD and offline renders](../../docs/sftp.md#argo-cd-and-offline-renders).
If you already set `sftp.serviceTokenSecret` without `sftp.apiURL`, check
before upgrading that the Secret exists and holds a valid token, because it is
used from now on. The SFTP server also limits how many extension requests one
session runs at once, so a signed-in client can no longer use up the pod's
memory. [PR #1404](https://github.com/GameplanePanel/Gameplane/pull/1404)
