# API versioning

The HTTP API has versions from Gameplane 0.7.0 on. The API of that release is v1.
A client written for v1 keeps working after an upgrade.

## Addresses

| Address | Meaning |
| --- | --- |
| `/api/v1/servers` | Version 1 of the route. Use this form in new clients. |
| `/servers` | The same route without a version. It means v1 and stays as long as v1 does. |
| `/api/v2/...` | Does not exist yet, so it answers 404. It opens with the first breaking change. |

Some addresses never get a version, and answer 404 under every version:

- `/auth/oidc/...`, because the callback address is registered at your identity provider
- `/shares` and everything under it, because the address holds the share token and is kept out of access logs
- `/healthz` and `/readyz`, which are for probes
- `/sftp/v1/...`, which only the SFTP endpoint uses

The [OpenAPI document](../api/docs/openapi.yaml) lists every route.

## Rules

1. **New things extend v1.** A new route, a new optional field or parameter in a request, and a new field in an answer all go in v1.
2. **A breaking change goes in the next version.** v1 of the route stays as it was. Only the routes that change get new code.
3. **Every version has every route.** `/api/v2/servers` runs the v1 code when `/servers` did not change in v2, so a client can use one version for everything.
4. **A released version is a promise.** `/api/v2` opens in the release that ships the first breaking change. After that release, the next breaking change goes in v3, also for a route that did not change in v2, because v2 clients already call it. Collect breaking changes and ship them together.
5. **At most two versions exist.** When v3 comes out, v1 ends: `/api/v1` and the addresses without a version stop working, and code that only v1 used is removed. Routes that never changed keep running in v2 and v3, so nothing has to be moved.
6. **v1 can end earlier** when it can no longer be maintained.

The changelog marks the end of a version as `Breaking:`.

In the code, `latestAPIVersion` (`api/cmd/api_version.go`) opens a version. A handler
that changed checks `handlers.APIVersion(ctx) >= 2`. The others need nothing.

These changes break a route:

- removing the route, a field or a parameter, or renaming one
- changing the type or the meaning of a field
- making an optional field or parameter required, or refusing a value that was accepted
- removing a success status code that clients rely on

Clients must ignore fields and values they do not know, since v1 can gain them.

Deprecated fields that were in 0.7.0, such as `expiresIn` of a share link, are part of v1. They stay until v1 ends.

A security fix can break v1 when there is no other way to close the hole.

## Kubernetes objects in answers

Routes such as `/servers` and `/templates` return Kubernetes objects. Renaming or
removing a field of those custom resources breaks v1 too, unless the API translates
it. Adding a field does not.

## What CI checks

Both checks run for every change to the API:

- `hack/check-api-v1.sh` compares the OpenAPI document with the one of the newest release and fails on a breaking change. Until a release after 0.7.0 exists, it compares with the target branch.
- `TestOpenAPIMatchesRoutes` fails when a route is missing from the OpenAPI document, or when the document lists a route that does not exist.

The first check only sees what the document describes. Fields left open there, such
as most of a Kubernetes object's `spec`, and changes of meaning need a reviewer.

When v1 ends, or the document was wrong and the API did not change, a
maintainer lists the reported message in `api/docs/v1-allowed-breaks.txt`. Say why in the pull request.
