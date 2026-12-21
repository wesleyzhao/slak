package main

import (
	"database/sql"
	"fmt"
)

// schema.sql is the original v1 baseline. New and existing rooms take the
// same path. Keep credentials, event IDs and receipts intact during upgrade.
// Only restore rotates the generation and discards pending authorizations.
func migrateChannels(tx *sql.Tx) error {
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch version {
	case 2:
		return nil
	case 1:
		// SQLite requires a NULL default when adding a foreign key to a
		// populated table. Enforce NOT NULL after backfilling every row.
		_, err := tx.Exec(`
CREATE TABLE channels (name TEXT NOT NULL PRIMARY KEY);
INSERT INTO channels(name) VALUES('general');
ALTER TABLE messages ADD COLUMN channel TEXT REFERENCES channels(name);
UPDATE messages SET channel='general';
ALTER TABLE messages ALTER COLUMN channel SET NOT NULL;
CREATE INDEX messages_by_channel ON messages(channel,parent,id);

CREATE TABLE subscriptions (
    actor INTEGER NOT NULL REFERENCES actors(id),
    channel TEXT NOT NULL REFERENCES channels(name),
    PRIMARY KEY(actor,channel)
);
INSERT INTO subscriptions(actor,channel) SELECT id,'general' FROM actors WHERE revoked=0;
CREATE TABLE mentions (
    message INTEGER NOT NULL REFERENCES messages(id),
    actor INTEGER NOT NULL REFERENCES actors(id),
    PRIMARY KEY(message,actor)
);
CREATE INDEX mentions_by_actor ON mentions(actor,message);
CREATE INDEX event_by_message ON events(message,kind);
CREATE INDEX event_by_kind ON events(kind,id);
PRAGMA user_version=2;`)
		if err != nil {
			return fmt.Errorf("upgrade channels: %w", err)
		}
		return checkSchema(tx)
	default:
		return fmt.Errorf("unsupported schema version %d", version)
	}
}
