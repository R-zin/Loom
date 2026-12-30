---
title: Backup and upgrades
description: What to save, how to get it back, and how to move to a newer version of Loom.
weight: 40
keywords: [dump, disaster recovery, migrate, version, update]
---
Two things are worth saving, and they belong in two different places:

- **The database** holds your services, operations and callers, and the encrypted keys.
- **The master key** opens those keys. Without it, a backup of the database still has everything but the keys.

Keep the master key in a password manager or wherever else your secrets are, and never next to the backups. Whoever has both can read all your keys.

## Back up the database

With SQLite, let `sqlite3` make the copy while Loom runs:

```sh
sqlite3 loom.db ".backup 'loom-$(date +%F).db'"
```

Do not simply copy the file. The latest changes are in a second one, `loom.db-wal`, until SQLite moves them over. Loom's container image has no `sqlite3`. Run the command on the host, or stop Loom and then copy `loom.db`, which is complete at that point.

With PostgreSQL:

```sh
pg_dump --format=custom --file="loom-$(date +%F).dump" "$LOOM_DATABASE_URL"
```

## Restore a backup

1. **Stop Loom.**
2. **Put the database back.** With SQLite, replace `loom.db`, and delete `loom.db-wal` and `loom.db-shm` if they are there, because they belong to the old file. With PostgreSQL, restore into an empty database:

   ```sh
   pg_restore --dbname="$LOOM_DATABASE_URL" loom-2026-12-29.dump
   ```
3. **Start Loom with the master key from the time of the backup.** If you have replaced it since then, use both: `LOOM_MASTER_KEYS=NEW,OLD`.
4. **Send a request to each API.** Only this shows that Loom can read the keys. If the master key does not fit, Loom starts all the same, but answers with `credentials_rejected`, and its log says `cannot decrypt secret`.
{.steps}

Try this once before you need it. A backup that nobody has ever restored is only a hope.

## What is not in a backup

Loom keeps some things only in memory, and forgets them when it stops: how much of its quota each key has used, which keys rest, and the answers to requests with an idempotency key. So after a restart every key begins with a full quota, and Loom learns from the first `429` which ones still have to rest.

## Upgrade

Loom has no numbered releases yet. A newer version is a newer commit of the repository.

1. **Read what has changed**, in the [history of the repository](https://github.com/R-zin/Loom/commits/main).
2. **Back up the database.**
3. **Build the new version** as you did the [first time](../start/install.md):

   ```sh
   git pull
   make build
   ```
4. **Replace the program or the image, and restart Loom.** If the new version needs other tables, it changes them when it starts. If several processes start together, one of them does it and the others wait.
5. **Check it:** `/readyz` answers `ready`, and a request to one of your APIs succeeds.
{.steps}

An older version does not start with a database that a newer one has changed. It says `database is at version 4 but this binary only knows 3`. So to go back, restore the backup from step 2.
