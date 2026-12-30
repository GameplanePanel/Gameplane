# API versioning

The HTTP API has versions from Gameplane 0.7.0 on. The API of that release is v1.
A client written for v1 keeps working after an upgrade.

## Addresses

| Address | Meaning |
| --- | --- |
| `/api/v1/servers` | Version 1 of the route. Use this form in new clients. |
| `/servers` | The same route without a version. It means v1 and stays as long as v1 of that route does. |
| `/api/v2/...` | Only the routes that needed a breaking change. There are none yet, so it answers 404. |

Some addresses never get a version, and answer 404 under `/api/v1`:

- `/auth/oidc/...`, because the callback address is registered at your identity provider
- `/shares` and everything under it, because the address holds the share token and is kept out of access logs
- `/healthz` and `/readyz`, which are for probes
- `/sftp/v1/...`, which only the SFTP endpoint uses

The [OpenAPI document](../api/docs/openapi.yaml) lists every route.

## Rules

1. **New things extend v1.** A new route, a new optional field or parameter in a request, and a new field in an answer all go in v1.
2. **A breaking change makes a v2 of that route.** v1 of the route stays as it was. Routes that do not change stay v1 and get no v2.
3. **At most two versions of a route exist.** When a v3 of a route comes out, its v1 is removed.
4. **v1 can end earlier** when it can no longer be maintained. The changelog then marks the removal as `Breaking:`.

These changes break a route:

- removing the route, a field or a parameter, or renaming one
- changing the type or the meaning of a field
- making an optional field or parameter required, or refusing a value that was accepted
- removing a success status code that clients rely on

Clients must ignore fields and values they do not know, since v1 can gain them.

Deprecated fields that were in 0.7.0, such as `expiresIn` of a share link, are part of v1. They stay until v1 of the route ends.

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

When v1 of a route ends, or the document was wrong and the API did not change, a
maintainer lists the reported message in `api/docs/v1-allowed-breaks.txt`. Say why in the pull request.
