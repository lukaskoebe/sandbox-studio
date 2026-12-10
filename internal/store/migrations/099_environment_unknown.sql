-- What an environment does with a request that nothing has answered, of any kind
-- (docs/design/gates-and-grants.md, stage 4): 'ask' holds the action and asks a person, as
-- before; 'deny' records the request and fails the action at once, for unattended use.
ALTER TABLE environments ADD COLUMN unknown TEXT NOT NULL DEFAULT 'ask';
