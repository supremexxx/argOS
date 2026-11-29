CREATE TABLE user_passwords (
 user_id TEXT PRIMARY KEY,
 salt BLOB NOT NULL CHECK(length(salt)=16),
 password_hash BLOB NOT NULL CHECK(length(password_hash)=32),
 failures INTEGER NOT NULL DEFAULT 0 CHECK(failures BETWEEN 0 AND 5),
 blocked_until INTEGER NOT NULL DEFAULT 0,
 changed_at INTEGER NOT NULL,
 FOREIGN KEY(user_id) REFERENCES users(user_id) ON DELETE RESTRICT
) STRICT;
