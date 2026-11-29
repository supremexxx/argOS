CREATE TABLE user_passwords (
 user_id UUID PRIMARY KEY,
 salt BYTEA NOT NULL CHECK(length(salt)=16),
 password_hash BYTEA NOT NULL CHECK(length(password_hash)=32),
 failures INTEGER NOT NULL DEFAULT 0 CHECK(failures BETWEEN 0 AND 5),
 blocked_until BIGINT NOT NULL DEFAULT 0,
 changed_at BIGINT NOT NULL,
 FOREIGN KEY(user_id) REFERENCES users(user_id) ON DELETE RESTRICT
);
