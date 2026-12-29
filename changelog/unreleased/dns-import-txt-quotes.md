# Imported TXT records no longer keep the quotes of the zone file

Importing a zone file stored TXT values with their quotes, so SPF and DKIM records were served with stray quote characters and did not work. The import now stores the plain text, decodes escapes and joins long values that are split into several strings. Records imported before this version are not changed: open each imported TXT record and remove the quotes. See [Import a zone file once](../../docs/dns.md#import-a-zone-file-once).
