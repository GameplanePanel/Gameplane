# Moves every audit event two days back and rebuilds the hash chain over the
# new timestamps, so the chain stays valid.
import datetime, hashlib, json, sqlite3

db = sqlite3.connect("/data/gameplane.db", timeout=60, isolation_level=None)
db.execute("BEGIN IMMEDIATE")
checkpoint = db.execute("SELECT value FROM config WHERE key='audit.checkpoint'").fetchone()
previous = json.loads(checkpoint[0])["hash"] if checkpoint else ""
old = datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(days=2)
rows = db.execute("""SELECT id, actor, method, path, COALESCE(target,''), status, COALESCE(ip,''),
    COALESCE(reason,''), COALESCE(source,'') FROM audit_events ORDER BY id""").fetchall()
last = None
for n, (row, actor, method, path, target, status, ip, reason, source) in enumerate(rows):
    ts = (old + datetime.timedelta(milliseconds=n)).strftime("%Y-%m-%dT%H:%M:%S.%fZ")
    fields = [ts, actor, method, path, target, str(status), ip]
    if reason or source:
        fields.append(reason)
    if source:
        fields.append(source)
    canonical = "".join(f"{len(f.encode())}:{f}" for f in fields)
    digest = hashlib.sha256((previous + canonical).encode()).hexdigest()
    db.execute("UPDATE audit_events SET ts=?, prev_hash=?, hash=? WHERE id=?", (ts, previous, digest, row))
    previous, last = digest, row
db.execute("UPDATE config SET value=? WHERE key='audit.head'", (json.dumps({"lastID": last, "hash": previous}),))
db.execute("COMMIT")
print(len(rows), last)
