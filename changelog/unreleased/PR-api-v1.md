# The HTTP API has versions

Every API route now also answers under `/api/v1`. The addresses without a version
keep working and mean v1, so scripts and apps need no change. From now on v1 only
gains things: a breaking change gets a v2 of that route, and v1 of it stays until a
v3 comes out or it can no longer be maintained. See
[API versioning](https://github.com/GameplanePanel/Gameplane/blob/master/docs/api-versioning.md).
