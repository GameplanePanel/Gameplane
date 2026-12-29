# The last wake time of a sleeping server is no longer lost

`status.idle.lastWakeTime` could stay empty after a server woke up, when another change to the server landed at the same moment. The operator now saves the time together with the wake itself. Nothing to do on upgrade.
