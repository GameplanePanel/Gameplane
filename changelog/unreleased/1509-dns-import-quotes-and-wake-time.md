# Imported TXT records no longer keep the quotes of the zone file

Importing a zone file stored TXT values with their quotes, so SPF and DKIM records were served with stray quote characters and did not work. The import now stores the plain text, decodes escapes and joins long values that are split into several strings. Records imported before this version are not changed: open each imported TXT record and remove the quotes. See [Import a zone file once](../../docs/dns.md#import-a-zone-file-once).

Also fixed: `status.idle.lastWakeTime` could stay empty after a server woke up, when another change to the server landed at the same moment. The operator now saves the time together with the wake itself. Nothing to do on upgrade. [PR #1509](https://github.com/GameplanePanel/Gameplane/pull/1509)
