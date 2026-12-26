# db-soak

The 24-hour run of the bundled PostgreSQL database (spec 055, FR-030). It is
the proof asked for before PostgreSQL becomes the default database. CI does
not run it: a hosted runner ends after six hours.

**Use a disposable cluster only.** It stops the main copy of the database
every 30 minutes and creates about 17,000 accounts in the panel it tests.

## What it does

- Before the time of the run starts it reads the Cluster object of the
  database and waits, for up to 10 minutes, until every copy the Cluster asks
  for is ready, every copy but the main one confirms each change (the main
  copy's own count, which also sees a stopped copy whose Pod stays ready), and
  every API Pod runs the expected panel image. If that does not happen, or if
  it cannot tell what it is testing, it stops with an error and measures
  nothing.
- Signs in once a minute and creates one account every 5 seconds. An account
  the panel confirmed is a confirmed write.
- Every 30 minutes it deletes the Pod of the main database copy without a
  grace period. It does so only while every copy is ready and every copy but
  the main one confirms each change: a loss it has to skip fails the run.
  Five minutes later it reads all accounts back and looks for every confirmed
  one.
- Once a minute it compares the Cluster object and the API Pods with what the
  run started from.
- Once a minute it reads the open database connections of the API from the
  API's metrics port, with the monitoring certificate.
- Every hour it writes the result so far into the ConfigMap `db-soak-result`.

## What passes

| Check | Limit |
|---|---|
| Confirmed writes lost | 0 |
| Failed requests more than 2 minutes after a loss | the last third of the run shows at most 2 more than the first third |
| Open database connections of the API | the median of the last third is at most 3 above the first third |
| Writes without a working one after a loss | at most 90 seconds, from the start of the first write that failed to the end of the first one that worked again. Writes that fail again later are another interruption, measured on its own; all interruptions after one loss together are at most 90 seconds too |
| Writes at the end of the run | working, whatever made them fail: the last write of the run worked, and one more write after the planned time is confirmed and found when the accounts are read back. A panel that only reads at the end fails the run |
| Writes that the panel confirmed | at least 90 percent of the writes sent and of the writes planned for the whole run, and at least one before and after every loss |
| Failed requests more than 2 minutes after a loss, whole run | at most 1 percent of all requests |
| Readings of the open database connections | at least 3, and more that worked than failed |
| Copies ready again before the next loss | every time |
| Panel image | named by the tag of the tool's commit (`:sha-<commit>`), asked for by every API Pod and resolved to one digest |
| API restarts | 0, counted on the `api` container. Containers that the cluster adds to the Pods, such as the proxy of a service mesh, are not looked at |
| API Pods | the same Pods from start to end: a Pod that is gone or new fails the run, also when it never restarted |
| Database configuration | copies, image and confirming copies of the Cluster object unchanged from start to end |

Requests that fail in the 2 minutes after a loss are counted and reported, and
do not fail the run: a loss of the main copy interrupts writes for a few
seconds by design.

## What the result records

The result names what was tested, so that it can be compared with another run:
the commit of the tool, the panel image it expected and the digests the nodes
resolved for the API Pods, the version the chart wrote on the database, the
PostgreSQL image with its digests and major version, the CloudNativePG version
that manages the copies, how many copies must confirm a change, the size of a
copy's volume, the copies configured, and the copies ready and confirming when
the run started. Each loss records how many copies confirmed just before it.

Only an image named `repository:sha-<commit>`, with the commit of the tool,
counts as that commit's build. The tool refuses any other name: a tag such as
`edge` can be moved, and nothing in the cluster ties a digest to a commit.
For a trial with another image, pass `--exploratory`: the run works the same,
and its result starts with `PASS (exploratory: ...)` or `FAIL (exploratory:
...)` and carries `"exploratory": true`. Such a result is no proof of a
commit and must not be used as one. A commit tag could be moved by hand too,
so the result also names the digest the nodes resolved it to; compare it with
the digest the build published when in doubt.

The chart's commit is not written on the cluster. The commands below install
the chart from the same checkout that names the tool and the panel image, and
that is what ties the three together.

## Run it

It needs CloudNativePG and a panel of its own in the namespace
`gameplane-soak`, installed from a checkout of the commit under test with the
bundled database. A panel-only install touches no other Gameplane on the
cluster. The commit must be on `master`: its images are published under the
tag `sha-<short commit>`, and `image.tag` names them. Without it a checkout
runs the `edge` images, which follow `master` and can be another commit:

```sh
helm install gameplane-soak charts/gameplane --namespace gameplane-soak --create-namespace \
  --set operator.enabled=false,api.standalone=true,web.enabled=false,ingress.enabled=false,crds.autoApply.enabled=false \
  --set api.db.driver=postgres --set image.tag="sha-$(git rev-parse --short=7 HEAD)" --wait --timeout 10m
kubectl -n gameplane-soak create secret generic db-soak-admin --from-literal=password="$(openssl rand -hex 16)"
kubectl -n gameplane-soak get secret db-soak-admin -o jsonpath='{.data.password}' | base64 -d \
  | kubectl -n gameplane-soak exec -i deploy/gameplane-api -c api -- /api bootstrap-admin --username=admin --password-stdin --force
sed "s/GAMEPLANE_COMMIT/$(git rev-parse HEAD)/" test/e2e/cmd/db-soak/job.yaml | kubectl apply -f -
```

The last command puts the commit of the checkout into the Job. The Job builds
the tool from exactly that commit and expects the API Pods to run
`ghcr.io/gameplanepanel/gameplane/api:sha-<short commit>` of it; it refuses a
branch name, and it refuses to start when the panel runs anything else. Next
to the Job, `job.yaml` creates a service account that may read Pods, delete
them, keep the result and read the one Cluster object `gameplane-db`, a
ConfigMap that asks the panel's issuer for a monitoring certificate, and a
NetworkPolicy that lets the Job's Pod read the metrics port of the database
copies. Follow the run and read the result:

```sh
kubectl -n gameplane-soak logs -f job/db-soak
kubectl -n gameplane-soak get configmap db-soak-result -o jsonpath='{.data.summary\.txt}'
```

The Job succeeds only when every check passes. Remove everything with
`helm uninstall gameplane-soak -n gameplane-soak` and
`kubectl delete namespace gameplane-soak`.

## Limits of the result

- One client and one panel: it shows that nothing is lost and nothing leaks
  over a day, not how much load the database carries.
- The losses are Pod deletions. A machine that freezes is covered by the
  `bundled-db` end-to-end tests.
- If the Job's own Pod is lost, the run is over and has to be started again;
  the ConfigMap keeps what it had measured.
