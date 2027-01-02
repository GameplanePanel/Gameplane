# API versioning

The HTTP API has versions from Gameplane 0.7.0 on. The API of that release is v1.
A client written for v1 keeps working after an upgrade.
The `/api/v1/...` addresses exist from Gameplane 0.7.1.

## Addresses

| Address | Meaning |
| --- | --- |
| `/api/v1/servers` | Version 1 of the route. Use this form in new clients. |
| `/servers` | The same route without a version. It means v1 and stays as long as v1 of that route does. |
| `/api/v2/...` | Does not exist yet, so it answers 404. It opens when the first route gets its own v2. |

Some addresses never get a version, and answer 404 under every version:

- `/auth/oidc/...`, because the callback address is registered at your identity provider
- `/shares` and everything under it, because the address holds the share token and is kept out of access logs
- `/healthz` and `/readyz`, which are for probes
- `/sftp/v1/...`, which only the SFTP endpoint uses

The [OpenAPI document](../api/docs/openapi.yaml) lists every route.

## Rules

1. **New things extend v1.** A new route, a new optional field or parameter in a request, and a new field in an answer all go in v1.
2. **A breaking change gives that route its next version.** The route gets its own v2, and v1 of it stays as it was. This also holds after v2 of other routes is released. A route gets a v3 only when a released v2 of its own exists.
3. **Every other route keeps its code.** `/api/v2/servers` runs the v1 code as long as `/servers` has no v2 of its own.
4. **At most two versions of a route exist.** When a route gets a v3, its v1 ends, also at the address without a version. Other routes keep their v1.
5. **v1 of a route can end earlier** when it can no longer be maintained.

The changelog marks the end of a version as `Breaking:`.

### Which address stays the same

`/api/v1/...` never changes for a route until its v1 ends.

`/api/v2/...` only stays the same for routes that have their own v2. For any other
route it means "v1 for now": the answer changes when that route gets its v2. The
OpenAPI document lists `/api/v2/<route>` for each route that has its own v2. Use
`/api/v1` for all the others.

### Adding a version to a route

1. In the handler, check `handlers.APIVersion(ctx) >= 2` for the new behaviour. Routes that do not change need nothing.
2. For the first v2 of any route, raise `latestAPIVersion` in `api/cmd/api_version.go`. This opens `/api/v2`.
3. Add the route to the OpenAPI document as `/api/v2/<route>` with `servers: [{ url: / }]`, and leave its v1 entry as it is.

### What breaks a route

These changes do:

- removing the route, a field or a parameter, or renaming one
- changing the type or the meaning of a field
- making an optional field or parameter required, or refusing a value that was accepted
- removing a success status code that clients rely on

Clients must ignore fields and values they do not know, since v1 can gain them.

Deprecated fields that were in 0.7.0, such as `expiresIn` of a share link, are part of v1. They stay until v1 of the route ends.

A security fix can break a version when there is no other way to close the hole.

## Kubernetes objects in answers

Routes such as `/servers` and `/templates` return Kubernetes objects. Renaming or
removing a field of those custom resources breaks v1 too, unless the API translates
it. Adding a field does not.

## What CI checks

Both checks run for every change to the API:

- `hack/check-api-v1.sh` compares the OpenAPI document with the one of the newest release and fails on a breaking change, in v1 and in every route that has its own v2. Until a release after 0.7.0 exists, it compares with the target branch.
- `TestOpenAPIMatchesRoutes` fails when a route is missing from the OpenAPI document, or when the document lists a route or a version that does not exist.

The first check only sees what the document describes. Fields left open there, such
as most of a Kubernetes object's `spec`, and changes of meaning need a reviewer.

When v1 of a route ends, or the document was wrong and the API did not change, a
maintainer adds one line per change to `api/docs/v1-allowed-breaks.txt`: the method,
the path and the message, separated by spaces, with the message exactly as CI prints
it. For example:

```text
GET /example removed the success response with the status `200`
```

Say why in the pull request.
