CREATE TABLE rate_windows (
 digest BYTEA NOT NULL CHECK(length(digest)=32),
 window_start BIGINT NOT NULL,
 attempts INTEGER NOT NULL CHECK(attempts>0),
 PRIMARY KEY(digest,window_start)
);
CREATE INDEX rate_windows_age ON rate_windows(window_start);
