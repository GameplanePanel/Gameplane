# Contract: chart values

```yaml
pushRelay:
  # Off by default. When false nothing is deployed and the app reports "alerts are not available on this panel".
  enabled: false
  # Empty => {image.registry}/push-relay:{image tag}. Set a full reference to pin.
  image: ""
  # Public URL devices use to reach the relay. Empty => the panel's ingress host with path /push.
  publicURL: ""
  resources: {}
  apns:
    # Name of an admin-made Secret in the release namespace with keys:
    #   key.p8 (the Apple push key), keyId, teamId
    # Empty => iPhones get alerts only while the app is open.
    existingSecret: ""
    # Bundle identifier of the iOS app as signed by the admin. Required with existingSecret.
    bundleId: ""
```

Rules:

- `pushRelay.enabled=true` adds: one Deployment (1 replica, restricted pod security, no ServiceAccount token), one ClusterIP Service, a NetworkPolicy (ingress from the API and from the ingress controller only; egress to DNS and to public addresses on 443), an ingress path `/push` on the panel host, and a generated Secret holding the API-relay shared key (kept across upgrades).
- `apns.existingSecret` without `apns.bundleId` (or the reverse) fails the chart's value check with a plain message.
- The chart never creates or reads the Apple key itself; the relay mounts the admin's Secret read-only.
- Remote game clusters need nothing: the relay runs only next to the central API.
- `make dev-load` image list and `hack` image checks gain `push-relay` (`check-dev-load-images`).
