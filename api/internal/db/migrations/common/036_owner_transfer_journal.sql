-- A Kubernetes ownership change and SQL audit cannot share a transaction.
-- Keep the reviewed action delta until the matching Kubernetes receipt is seen.
CREATE TABLE access_owner_transfer_journal (
    operation_id TEXT PRIMARY KEY,
    receipt TEXT NOT NULL,
    audit_event TEXT NOT NULL
);
