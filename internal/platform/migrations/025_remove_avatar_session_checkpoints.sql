-- InRealm does not own Avatar transforms, locomotion or physics in the current
-- SL-compatibility phase. Session resume rotates the session ticket only; it
-- must not persist or restore Avatar position, rotation, velocity or grounded
-- state. Remove the obsolete table rather than leaving sensitive stale state
-- available to future runtime code.
DROP TABLE IF EXISTS world_session_checkpoints;
