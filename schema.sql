CREATE TABLE meta (generation TEXT PRIMARY KEY, origin TEXT NOT NULL DEFAULT '');
CREATE TABLE actors (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  role TEXT NOT NULL,
  digest TEXT UNIQUE,
  revoked INTEGER NOT NULL DEFAULT 0,
  reconnect_digest TEXT UNIQUE
);
CREATE TABLE invites (
  digest TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  expiry INTEGER NOT NULL,
  actor INTEGER
);
CREATE TABLE messages (id INTEGER PRIMARY KEY, author INTEGER NOT NULL REFERENCES actors, parent INTEGER REFERENCES messages, body TEXT NOT NULL, at INTEGER NOT NULL, kind TEXT NOT NULL DEFAULT 'chat', task INTEGER);
CREATE TABLE tasks (id INTEGER PRIMARY KEY, message INTEGER NOT NULL REFERENCES messages, agent INTEGER NOT NULL REFERENCES actors, brief TEXT NOT NULL, evidence TEXT NOT NULL, state TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 1, lease INTEGER NOT NULL DEFAULT 0, expiry INTEGER NOT NULL DEFAULT 0, result INTEGER REFERENCES messages, demo INTEGER NOT NULL DEFAULT 0);
CREATE TABLE decisions (task INTEGER NOT NULL REFERENCES tasks, revision INTEGER NOT NULL, result INTEGER NOT NULL REFERENCES messages, reviewer INTEGER NOT NULL REFERENCES actors, at INTEGER NOT NULL, PRIMARY KEY (task,revision));
CREATE UNIQUE INDEX onedemo ON tasks(demo) WHERE demo=1 AND state!='accepted';
CREATE TABLE events (id INTEGER PRIMARY KEY, at INTEGER NOT NULL, actor INTEGER NOT NULL, kind TEXT NOT NULL, task INTEGER, message INTEGER, revision INTEGER);
CREATE TABLE receipts (actor INTEGER NOT NULL, key TEXT NOT NULL, fingerprint TEXT NOT NULL, response TEXT NOT NULL, PRIMARY KEY (actor,key));
CREATE TABLE revisions (task INTEGER NOT NULL REFERENCES tasks, revision INTEGER NOT NULL, agent INTEGER NOT NULL REFERENCES actors, evidence TEXT NOT NULL, result INTEGER REFERENCES messages, PRIMARY KEY(task,revision));
CREATE INDEX event_task_kind ON events(task,kind);
CREATE INDEX tasks_by_agent ON tasks(agent,state,id);
CREATE INDEX message_parent_id ON messages(parent,id);
CREATE INDEX message_replies ON messages(id DESC) WHERE parent IS NOT NULL;
CREATE INDEX task_by_message ON tasks(message,id);
CREATE INDEX result_by_message ON revisions(result);
PRAGMA user_version=3;
