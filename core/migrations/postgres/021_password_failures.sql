CREATE TABLE password_failures (
 user_id UUID NOT NULL,
 client BYTEA NOT NULL CHECK(length(client)=32),
 failures INTEGER NOT NULL DEFAULT 0 CHECK(failures>=0),
 blocked_until BIGINT NOT NULL DEFAULT 0,
 updated_at BIGINT NOT NULL,
 PRIMARY KEY(user_id,client),
 FOREIGN KEY(user_id) REFERENCES users(user_id) ON DELETE RESTRICT
);
