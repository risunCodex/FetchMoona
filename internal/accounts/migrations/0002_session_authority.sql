ALTER TABLE users
    ADD COLUMN session_version BIGINT NOT NULL DEFAULT 1 CHECK (session_version > 0),
    ADD COLUMN security_changed_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE users
    DROP CONSTRAINT users_role_check,
    ADD CONSTRAINT users_role_check CHECK (role IN ('user', 'moderator', 'admin'));
