# Existing servers keep their quick actions and metrics

Servers created before 0.7.0 have no recorded template origin, which quick
actions and metrics now need. The operator adds it after the upgrade without
restarting the servers. A server that still runs an older template revision
gets it with its next template update.
