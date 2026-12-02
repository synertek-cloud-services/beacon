-- The relay's agent leg needs its own per-session credential (previously the
-- session id alone). Rows without a hash can no longer be joined as agent.
ALTER TABLE sessions ADD COLUMN agent_auth_hash TEXT;
-- Retire report tokens issued before this change.
UPDATE sessions SET report_token_hash = NULL;
