ALTER TABLE jobs ADD COLUMN last_error TEXT CHECK (last_error IS NULL OR last_error IN ('validation','unauthorized','forbidden','not-found','conflict','unavailable','deadline','internal'));
