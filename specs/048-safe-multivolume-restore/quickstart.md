# Quickstart: check safe multi-volume restore by hand

Run on a disposable cluster (kubelab), never on a real install. Needs a default storage class (or `backups.uploadStagingStorageClass`) with room for archive + 2 × the server's claims.

1. Create a server with one extra volume (for example a Minecraft server with a `mods` volume). Start it, let it write its world, stop it. Note a checksum of each volume (`find . -type f -exec sha256sum {} + | sort | sha256sum` from a debug Pod).
2. **Later volume fails**: download a backup, unpack it, add a file to `volumes/mods/` larger than the `mods` claim, repack, upload and confirm. Expect: the restore ends Failed, the message names `mods`, says the data was put back, and both checksums match step 1. The staging claim is gone.
3. **Copy cut off**: upload the original backup, confirm, and delete the `<restore>-copy` Pod as soon as it runs. Expect: a `<restore>-rollback-1` Pod runs, the restore ends Failed with the put-back message, checksums match step 1.
4. **Roll-back fails** (optional, needs a way to break the volume, for example cordon and drain the node during the roll-back three times): expect the restore Failed, the server stopped, `status.upload.safetyCopy.keptClaimName` set, the claim labelled `restore.gameplane.local/safety-copy-kept=true` with a keep-until date 7 days out.
5. **Success**: upload the original backup and confirm. Expect: Succeeded, the server starts on the restored data, no staging claim left.
6. Dashboard: before confirming, the danger note says the old data is put back if the copy fails; the failed screen in steps 2 and 3 says "Old data put back"; in step 4 it names the kept claim. Check light, dark and mobile.
