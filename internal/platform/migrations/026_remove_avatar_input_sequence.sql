-- Avatar movement and locomotion are owned by Second Life in this release.
-- The old client input sequence was only meaningful to InRealm movement
-- simulation and is not part of session presence or durable event ACK state.
ALTER TABLE world_sessions
    DROP COLUMN IF EXISTS last_client_input_seq;
