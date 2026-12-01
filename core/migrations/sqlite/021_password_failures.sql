CREATE TABLE password_failures (
 user_id TEXT NOT NULL,
 client BLOB NOT NULL CHECK(length(client)=32),
 failures INTEGER NOT NULL DEFAULT 0 CHECK(failures>=0),
 blocked_until INTEGER NOT NULL DEFAULT 0,
 updated_at INTEGER NOT NULL,
 PRIMARY KEY(user_id,client),
 FOREIGN KEY(user_id) REFERENCES users(user_id) ON DELETE RESTRICT
) STRICT;
