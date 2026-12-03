-- Durable published policy and the last explicit decision. Normalized rows
-- supply the same permissions to the live evaluator and indexed role lookups.
CREATE TABLE access_template_reviews (
    template_identity TEXT PRIMARY KEY,
    policy TEXT NOT NULL
);
