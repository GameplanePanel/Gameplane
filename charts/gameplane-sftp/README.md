# gameplane-sftp

SFTP access to the files of game servers. Players and admins sign in with their panel account or an SSH key, and the panel's API checks every login and file operation.

```sh
helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp \
  --version <Gameplane version> --namespace gameplane-system
```

Install it in the namespace of the `gameplane` release, with this release name. Settings: [`values.yaml`](values.yaml). Guide: [`docs/sftp.md`](../../docs/sftp.md).
